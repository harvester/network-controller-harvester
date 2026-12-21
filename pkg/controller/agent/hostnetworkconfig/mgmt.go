package hostnetworkconfig

import (
	"errors"
	"fmt"
	"time"

	"github.com/sirupsen/logrus"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/util/retry"

	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/network/iface"
	"github.com/harvester/harvester-network-controller/pkg/utils"
)

// The management interface (mgmt-br or mgmt-br.<vid>) is the same on every node of a
// cluster. The agent detects it locally on startup and publishes it once, as the
// utils.KeyMgmtInterface annotation of the mgmt ClusterNetwork:
//
//   - Local detection: the management link holding the node IP (provided-node-ip),
//     otherwise the device of the default route. Both are exact or fail; neither guesses.
//   - The annotation is written only if empty and never overwritten. Every other agent
//     only verifies it, so a node that differs is reported instead of changing it.
//   - Per-node decisions (tunnel interface, HostNetworkConfig guards) prefer the local
//     result and use the annotation when local detection fails. The webhook uses the
//     annotation, which also covers nodes that have not joined yet.

// apiBackoff retries API calls made during agent startup, before informers are
// synced, for about half a minute (1s, 2s, 4s, 8s, 16s).
var apiBackoff = wait.Backoff{Duration: time.Second, Factor: 2, Steps: 6}

// publishBackoff retries publishing the annotation in the background.
var publishBackoff = wait.Backoff{Duration: 2 * time.Second, Factor: 2, Steps: 8, Cap: time.Minute}

// mgmtDecision is the outcome of combining local detection with the annotation.
type mgmtDecision struct {
	use      string // management interface this agent uses; "" if unknown
	publish  bool   // write the annotation because it is empty
	mismatch bool   // the annotation disagrees with local detection
}

// resolveMgmtInterface combines the locally detected management interface (local, ""
// if detection failed) with the one recorded on the mgmt ClusterNetwork (annotated).
func resolveMgmtInterface(local, annotated string) mgmtDecision {
	if !utils.IsMgmtInterfaceName(annotated) {
		annotated = "" // ignore an empty or malformed annotation
	}
	switch {
	case local != "" && annotated == "":
		return mgmtDecision{use: local, publish: true}
	case local != "" && annotated != local:
		return mgmtDecision{use: local, mismatch: true}
	case local != "":
		return mgmtDecision{use: local}
	default:
		return mgmtDecision{use: annotated}
	}
}

// detectMgmtInterface finds this node's management interface and publishes it.
func (h *Handler) detectMgmtInterface() (string, error) {
	nodeIP, family := h.getNodePrimaryIP()
	local, localErr := iface.GetMgmtInterface(nodeIP, family)
	if localErr != nil {
		logrus.Warnf("failed to detect management interface on node %s (primary ip %q): %v", h.nodeName, nodeIP, localErr)
		local = ""
	}

	annotated, err := h.getMgmtInterfaceAnnotation()
	if err != nil {
		logrus.Warnf("failed to read %s annotation of cluster network %s: %v", utils.KeyMgmtInterface, utils.ManagementClusterNetworkName, err)
	}

	d := resolveMgmtInterface(local, annotated)
	switch {
	case d.use == "":
		return "", fmt.Errorf("no management interface found on node %s and none recorded on cluster network %s: %w",
			h.nodeName, utils.ManagementClusterNetworkName, localErr)
	case d.mismatch:
		logrus.Errorf("node %s detected management interface %s, but cluster network %s records %s; using %s on this node. "+
			"All nodes are expected to share the management VLAN; fix the node or the %s annotation",
			h.nodeName, local, utils.ManagementClusterNetworkName, annotated, local, utils.KeyMgmtInterface)
	case local == "":
		logrus.Infof("node %s uses management interface %s recorded on cluster network %s", h.nodeName, d.use, utils.ManagementClusterNetworkName)
	}
	if d.publish {
		go h.publishMgmtInterfaceWithRetry(d.use)
	}
	return d.use, nil
}

func (h *Handler) getMgmtInterfaceAnnotation() (string, error) {
	var annotated string
	err := retry.OnError(apiBackoff, func(err error) bool { return !apierrors.IsNotFound(err) }, func() error {
		cn, err := h.cnClient.Get(utils.ManagementClusterNetworkName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		annotated = cn.Annotations[utils.KeyMgmtInterface]
		return nil
	})
	return annotated, err
}

func (h *Handler) publishMgmtInterfaceWithRetry(mgmtIntf string) {
	err := retry.OnError(publishBackoff, func(err error) bool {
		return !apierrors.IsForbidden(err) && !errors.Is(err, errMgmtInterfaceRecorded)
	}, func() error {
		return publishMgmtInterface(h.cnClient, mgmtIntf)
	})
	switch {
	case err == nil:
	case errors.Is(err, errMgmtInterfaceRecorded):
		logrus.Errorf("not publishing management interface %s of node %s: %v", mgmtIntf, h.nodeName, err)
	default:
		logrus.Warnf("failed to publish management interface %s on cluster network %s (the webhook cannot reject HostNetworkConfigs on the management VLAN until it is published): %v",
			mgmtIntf, utils.ManagementClusterNetworkName, err)
	}
}

// errMgmtInterfaceRecorded means the annotation already holds a different interface.
var errMgmtInterfaceRecorded = errors.New("cluster network already records a different management interface")

// publishMgmtInterface sets the annotation on the mgmt ClusterNetwork if it is empty.
// It never overwrites a different value.
func publishMgmtInterface(client ctlnetworkv1.ClusterNetworkClient, mgmtIntf string) error {
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		cn, err := client.Get(utils.ManagementClusterNetworkName, metav1.GetOptions{})
		if err != nil {
			return err
		}
		switch current := cn.Annotations[utils.KeyMgmtInterface]; {
		case current == mgmtIntf:
			return nil
		case utils.IsMgmtInterfaceName(current):
			return fmt.Errorf("%w: %s", errMgmtInterfaceRecorded, current)
		}
		cnCopy := cn.DeepCopy()
		if cnCopy.Annotations == nil {
			cnCopy.Annotations = map[string]string{}
		}
		cnCopy.Annotations[utils.KeyMgmtInterface] = mgmtIntf
		if _, err := client.Update(cnCopy); err != nil {
			return err
		}
		logrus.Infof("published management interface %s on cluster network %s", mgmtIntf, utils.ManagementClusterNetworkName)
		return nil
	})
}
