// Package hostnetworkconfig coordinates the removal of a HostNetworkConfig.
//
// A HostNetworkConfig is a cluster scoped object, but its network configuration (the vlan
// sub-interface, the IP and the DHCP lease manager) lives on every node, and is cleaned up by the
// agent of that node. The manager owns the only finalizer of the object, and releases it when:
//
//   - every node which has a per-node status has marked it as cleaned up (CleanedUp condition),
//     nodes which no longer exist are not waited for, or
//   - the removal TTL has expired, the nodes that did not finish in time are reported in an event.
//
// Compared with one finalizer per node (or a shared finalizer which the first agent removes), this
// keeps a single finalizer on the object regardless of the cluster size, avoids update conflicts
// between agents (each agent only patches its own key of the per-node status) and keeps the
// per-node result visible on the object until it disappears.
package hostnetworkconfig

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/sirupsen/logrus"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/tools/record"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/config"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	ctlcorev1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
)

const (
	controllerName = "harvester-network-manager-hostnetworkconfig-controller"

	eventReasonRemovalTimeout = "RemovalTimeout"
)

type Handler struct {
	hncClient     ctlnetworkv1.HostNetworkConfigClient
	hncController ctlnetworkv1.HostNetworkConfigController
	nodeCache     ctlcorev1.NodeCache
	recorder      record.EventRecorder

	// now is replaceable in tests
	now func() time.Time
}

func Register(ctx context.Context, management *config.Management) error {
	hns := management.HarvesterNetworkFactory.Network().V1beta1().HostNetworkConfig()
	nodes := management.CoreFactory.Core().V1().Node()

	h := &Handler{
		hncClient:     hns,
		hncController: hns,
		nodeCache:     nodes.Cache(),
		recorder:      management.NewRecorder(controllerName, "", ""),
		now:           time.Now,
	}

	// The finalizer is managed here (and not with OnRemove), because the handler has to wait for the
	// agents and to be woken up when the TTL expires. A handler returning an error is retried with
	// an exponential backoff which can overshoot the TTL.
	hns.OnChange(ctx, controllerName, h.OnChange)

	return nil
}

func (h *Handler) OnChange(_ string, hnc *networkv1.HostNetworkConfig) (*networkv1.HostNetworkConfig, error) {
	if hnc == nil {
		return nil, nil
	}

	if hnc.DeletionTimestamp == nil {
		return h.ensureFinalizer(hnc)
	}

	if !slices.Contains(hnc.Finalizers, utils.HostNetworkConfigFinalizer) {
		return hnc, nil
	}

	return h.waitForCleanup(hnc)
}

func (h *Handler) ensureFinalizer(hnc *networkv1.HostNetworkConfig) (*networkv1.HostNetworkConfig, error) {
	if slices.Contains(hnc.Finalizers, utils.HostNetworkConfigFinalizer) {
		return hnc, nil
	}

	hncCopy := hnc.DeepCopy()
	hncCopy.Finalizers = append(hncCopy.Finalizers, utils.HostNetworkConfigFinalizer)
	updated, err := h.hncClient.Update(hncCopy)
	if err != nil {
		return nil, fmt.Errorf("failed to add finalizer to host network config %s: %w", hnc.Name, err)
	}
	return updated, nil
}

func (h *Handler) waitForCleanup(hnc *networkv1.HostNetworkConfig) (*networkv1.HostNetworkConfig, error) {
	pending, err := h.pendingNodes(hnc)
	if err != nil {
		return nil, err
	}

	if len(pending) == 0 {
		logrus.Infof("host network config %s has been cleaned up on all nodes, release the finalizer", hnc.Name)
		return h.releaseFinalizer(hnc)
	}

	ttl, ttlErr := utils.GetHostNetworkConfigRemovalTTL(hnc)
	if ttlErr != nil {
		// report, and go on with the default TTL
		logrus.Warnf("host network config %s: %v, use the default %v", hnc.Name, ttlErr, ttl)
	}

	remaining := hnc.DeletionTimestamp.Add(ttl).Sub(h.now())
	if remaining > 0 {
		logrus.Infof("host network config %s is waiting for the clean up of nodes %s, %v left before timeout",
			hnc.Name, strings.Join(pending, ", "), remaining.Round(time.Second))
		// agents' status updates also trigger this handler, the delayed enqueue is for the timeout
		h.hncController.EnqueueAfter(hnc.Name, remaining)
		return hnc, nil
	}

	msg := fmt.Sprintf("nodes %s did not finish the clean up of host network config in time (%v), release the finalizer",
		strings.Join(pending, ", "), ttl)
	logrus.Warnf("host network config %s: %s", hnc.Name, msg)
	h.recorder.Event(hnc, corev1.EventTypeWarning, eventReasonRemovalTimeout, msg)
	return h.releaseFinalizer(hnc)
}

// pendingNodes returns the sorted names of the nodes which have a status on the object, still
// exist, and have not marked it as cleaned up.
func (h *Handler) pendingNodes(hnc *networkv1.HostNetworkConfig) ([]string, error) {
	var pending []string
	for name, ns := range hnc.Status.NodeStatus {
		if utils.IsHostNetworkConfigNodeCleanedUp(ns) {
			continue
		}
		if _, err := h.nodeCache.Get(name); err != nil {
			if apierrors.IsNotFound(err) {
				// the node is gone, nobody can clean it up
				continue
			}
			return nil, fmt.Errorf("failed to get node %s: %w", name, err)
		}
		pending = append(pending, name)
	}
	sort.Strings(pending)
	return pending, nil
}

func (h *Handler) releaseFinalizer(hnc *networkv1.HostNetworkConfig) (*networkv1.HostNetworkConfig, error) {
	hncCopy := hnc.DeepCopy()
	hncCopy.Finalizers = slices.DeleteFunc(hncCopy.Finalizers, func(f string) bool {
		return f == utils.HostNetworkConfigFinalizer
	})
	updated, err := h.hncClient.Update(hncCopy)
	if err != nil {
		return nil, fmt.Errorf("failed to remove finalizer from host network config %s: %w", hnc.Name, err)
	}
	return updated, nil
}
