package vlanconfig

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
)

// The removal of a VlanConfig is coordinated here.
//
// A VlanConfig is a cluster scoped object, but its VLAN configuration (the bond and the bridge of the
// cluster network) lives on every node it matches, and is torn down by the agent of that node. Every
// agent used to register OnRemove with the same handler name, which makes all of them share one
// wrangler finalizer: the first agent that finished removed it, the object was purged, and the other
// agents could neither retry a failed teardown nor learn about the deletion at all.
//
// The manager owns the only finalizer now. The per-node completion record already exists: each agent
// has a VlanStatus for the VlanConfig, it deletes it when its teardown succeeded, and keeps it with
// Ready=false and the error message when it failed (and retries). The manager releases the finalizer when:
//
//   - no VlanStatus of the VlanConfig is left, ignoring the ones whose node no longer exists and the ones
//     which are already being deleted (the teardown is done, only the finalizer of the manager is left), or
//   - the removal TTL has expired, the nodes that did not finish in time are reported in an event.
//
// The finalizer key is the one the agents' OnRemove used, so existing objects keep working.

const eventReasonRemovalTimeout = "RemovalTimeout"

// CoordinateRemoval adds the finalizer to a VlanConfig, and releases it once the nodes have torn down.
func (h Handler) CoordinateRemoval(_ string, vc *networkv1.VlanConfig) (*networkv1.VlanConfig, error) {
	if vc == nil {
		return nil, nil
	}

	hasFinalizer := slices.Contains(vc.Finalizers, utils.VlanConfigFinalizer)
	mgmt := vc.Spec.ClusterNetwork == utils.ManagementClusterNetworkName

	if vc.DeletionTimestamp == nil {
		// the agents do not manage the vlan of the mgmt cluster network, nothing to wait for later
		if mgmt || hasFinalizer {
			return vc, nil
		}
		return h.addFinalizer(vc)
	}

	if !hasFinalizer {
		return vc, nil
	}
	// the mgmt vlanconfig may still carry the finalizer from an older version
	if mgmt {
		return h.releaseFinalizer(vc)
	}

	return h.waitForTeardown(vc)
}

// EnqueueVlanConfigOfStatus wakes up the VlanConfig when one of its VlanStatus changes (e.g. is deleted
// by the agent after a successful teardown, or reports a failure).
func (h Handler) EnqueueVlanConfigOfStatus(_ string, vs *networkv1.VlanStatus) (*networkv1.VlanStatus, error) {
	if vs != nil && vs.Status.VlanConfig != "" {
		h.vcController.Enqueue(vs.Status.VlanConfig)
	}
	return vs, nil
}

func (h Handler) addFinalizer(vc *networkv1.VlanConfig) (*networkv1.VlanConfig, error) {
	vcCopy := vc.DeepCopy()
	vcCopy.Finalizers = append(vcCopy.Finalizers, utils.VlanConfigFinalizer)
	updated, err := h.vcClient.Update(vcCopy)
	if err != nil {
		return nil, fmt.Errorf("failed to add finalizer to vlan config %s: %w", vc.Name, err)
	}
	return updated, nil
}

func (h Handler) releaseFinalizer(vc *networkv1.VlanConfig) (*networkv1.VlanConfig, error) {
	vcCopy := vc.DeepCopy()
	vcCopy.Finalizers = slices.DeleteFunc(vcCopy.Finalizers, func(f string) bool {
		return f == utils.VlanConfigFinalizer
	})
	updated, err := h.vcClient.Update(vcCopy)
	if err != nil {
		return nil, fmt.Errorf("failed to remove finalizer from vlan config %s: %w", vc.Name, err)
	}
	return updated, nil
}

func (h Handler) waitForTeardown(vc *networkv1.VlanConfig) (*networkv1.VlanConfig, error) {
	pending, err := h.pendingNodes(vc)
	if err != nil {
		return nil, err
	}

	if len(pending) == 0 {
		logrus.Infof("vlan config %s has been torn down on all nodes, release the finalizer", vc.Name)
		return h.releaseFinalizer(vc)
	}

	ttl, ttlErr := utils.GetVlanConfigRemovalTTL(vc)
	if ttlErr != nil {
		// report, and go on with the default TTL
		logrus.Warnf("vlan config %s: %v, use the default %v", vc.Name, ttlErr, ttl)
	}

	names := make([]string, 0, len(pending))
	for _, p := range pending {
		names = append(names, p.String())
	}

	remaining := vc.DeletionTimestamp.Add(ttl).Sub(h.now())
	if remaining > 0 {
		logrus.Infof("vlan config %s is waiting for the teardown of nodes %s, %v left before timeout",
			vc.Name, strings.Join(names, ", "), remaining.Round(time.Second))
		// the changes of the vlanstatuses also trigger this handler, the delayed enqueue is for the timeout
		h.vcController.EnqueueAfter(vc.Name, remaining)
		return vc, nil
	}

	msg := fmt.Sprintf("nodes %s did not finish the teardown of vlan config in time (%v), release the finalizer",
		strings.Join(names, ", "), ttl)
	logrus.Warnf("vlan config %s: %s", vc.Name, msg)
	h.recorder.Event(vc, corev1.EventTypeWarning, eventReasonRemovalTimeout, msg)
	return h.releaseFinalizer(vc)
}

type pendingNode struct {
	name string
	// the last teardown error reported by the agent, if any
	failure string
}

func (p pendingNode) String() string {
	if p.failure == "" {
		return p.name
	}
	return fmt.Sprintf("%s (%s)", p.name, p.failure)
}

// pendingNodes returns the nodes, sorted by name, whose VlanStatus of the VlanConfig is left, the node
// still exists, and the teardown is not done (the VlanStatus is not being deleted).
func (h Handler) pendingNodes(vc *networkv1.VlanConfig) ([]pendingNode, error) {
	vss, err := h.vsCache.List(labels.Set{utils.KeyVlanConfigLabel: vc.Name}.AsSelector())
	if err != nil {
		return nil, err
	}

	var pending []pendingNode
	for _, vs := range vss {
		if vs.DeletionTimestamp != nil {
			continue
		}

		nodeName := vs.Status.Node
		if nodeName == "" {
			nodeName = vs.Labels[utils.KeyNodeLabel]
		}
		if nodeName != "" {
			if _, err := h.nodeCache.Get(nodeName); err != nil {
				if apierrors.IsNotFound(err) {
					// the node is gone, nobody can tear it down
					continue
				}
				return nil, fmt.Errorf("failed to get node %s: %w", nodeName, err)
			}
		}

		p := pendingNode{name: nodeName}
		if p.name == "" {
			p.name = vs.Name
		}
		if networkv1.Ready.IsFalse(vs.Status) {
			p.failure = networkv1.Ready.GetMessage(vs.Status)
		}
		pending = append(pending, p)
	}

	sort.Slice(pending, func(i, j int) bool { return pending[i].name < pending[j].name })
	return pending, nil
}
