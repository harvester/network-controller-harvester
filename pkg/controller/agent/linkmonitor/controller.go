package linkmonitor

import (
	"context"
	"fmt"

	ctlcorev1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
	"github.com/sirupsen/logrus"
	"github.com/vishvananda/netlink"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/config"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/network/monitor"
	"github.com/harvester/harvester-network-controller/pkg/utils"
)

const (
	controllerName = "harvester-network-link-monitor-controller"
)

type Handler struct {
	nodeName string

	nodeCache    ctlcorev1.NodeCache
	vcCache      ctlnetworkv1.VlanConfigCache
	vcClient     ctlnetworkv1.VlanConfigClient
	lmController ctlnetworkv1.LinkMonitorController
	lmClient     ctlnetworkv1.LinkMonitorClient

	linkMonitor *monitor.Monitor
}

func Register(ctx context.Context, management *config.Management) error {
	lms := management.HarvesterNetworkFactory.Network().V1beta1().LinkMonitor()
	nodes := management.CoreFactory.Core().V1().Node()
	vcs := management.HarvesterNetworkFactory.Network().V1beta1().VlanConfig()

	h := &Handler{
		nodeName:     management.Options.NodeName,
		nodeCache:    nodes.Cache(),
		vcCache:      vcs.Cache(),
		vcClient:     vcs,
		lmController: lms,
		lmClient:     lms,
	}

	// initial and start link monitor
	h.linkMonitor = monitor.NewMonitor(&monitor.Handler{
		NewLink: h.UpdateLink,
		DelLink: h.UpdateLink,
	})
	go h.linkMonitor.Start(ctx)

	lms.OnChange(ctx, controllerName, h.OnChange)
	lms.OnRemove(ctx, controllerName, h.OnRemove)

	return nil
}

func (h Handler) OnChange(_ string, lm *networkv1.LinkMonitor) (*networkv1.LinkMonitor, error) {
	if lm == nil || lm.DeletionTimestamp != nil {
		return nil, nil
	}

	isMatch, err := h.isMatchCurrentNode(lm)
	if err != nil {
		return nil, err
	}
	if !isMatch {
		h.DeletePattern(lm)
		return lm, nil
	}

	logrus.Infof("link monitor %s has been changed, spec: %+v", lm.Name, lm.Spec)

	if h.isRuleChange(lm) {
		h.AddPattern(lm)
	}

	if err := h.syncLinkStatus(lm); err != nil {
		return nil, fmt.Errorf("synchronize links to link monitor %s failed, error: %w", lm.Name, err)
	}

	if lm.Name == utils.ManagementClusterNetworkName {
		return nil, h.updateMgmtVlanConfig()
	}

	return lm, nil
}

func (h Handler) OnRemove(_ string, lm *networkv1.LinkMonitor) (*networkv1.LinkMonitor, error) {
	if lm == nil {
		return nil, nil
	}

	logrus.Infof("link monitor %s has been removed", lm.Name)

	h.DeletePattern(lm)

	return lm, nil
}

func (h Handler) isMatchCurrentNode(lm *networkv1.LinkMonitor) (bool, error) {
	nodes, err := h.nodeCache.List(labels.Set(lm.Spec.NodeSelector).AsSelector())
	if err != nil {
		return false, err
	}

	for _, node := range nodes {
		// ignore the node to be deleted
		if node.Name == h.nodeName && node.DeletionTimestamp == nil {
			logrus.Debugf("lm %s matches node %s", lm.Name, node.Name)
			return true, nil
		}
	}

	return false, nil
}

func (h Handler) UpdateLink(key string, _ *netlink.LinkUpdate) error {
	h.lmController.Enqueue(key)
	return nil
}

func (h Handler) AddPattern(lm *networkv1.LinkMonitor) {
	pattern := monitor.NewPattern(lm.Spec.TargetLinkRule.TypeRule, lm.Spec.TargetLinkRule.NameRule)

	h.linkMonitor.AddPattern(lm.Name, pattern)
}

func (h Handler) DeletePattern(lm *networkv1.LinkMonitor) {
	h.linkMonitor.DeletePattern(lm.Name)
}

func (h Handler) isRuleChange(lm *networkv1.LinkMonitor) bool {
	pattern := h.linkMonitor.GetPattern(lm.Name)
	if pattern != nil {
		if pattern.Type == lm.Spec.TargetLinkRule.TypeRule && pattern.Name == lm.Spec.TargetLinkRule.NameRule {
			return false
		}
	}

	return true
}

func linkToLinkStatus(l netlink.Link) networkv1.LinkStatus {
	linkStatus := networkv1.LinkStatus{
		Name:        l.Attrs().Name,
		Index:       l.Attrs().Index,
		Type:        l.Type(),
		MAC:         l.Attrs().HardwareAddr.String(),
		Promiscuous: l.Attrs().Promisc != 0,
		MasterIndex: l.Attrs().MasterIndex,
		Speed:       utils.GetLinkSpeed(l.Attrs().Name),
	}

	switch l.Attrs().OperState {
	case netlink.OperUp:
		linkStatus.State = networkv1.LinkUp
	case netlink.OperDown:
		linkStatus.State = networkv1.LinkDown
	default:
		linkStatus.State = networkv1.LinkUnknown
	}

	return linkStatus
}

func (h Handler) updateStatus(lm *networkv1.LinkMonitor, linkStatusList []networkv1.LinkStatus) error {
	var currentLinkStatusList []networkv1.LinkStatus
	if lm.Status.LinkStatus != nil {
		currentLinkStatusList = lm.Status.LinkStatus[h.nodeName]
	}
	if compareLinkStatusList(currentLinkStatusList, linkStatusList) {
		return nil
	}

	lmCopy := lm.DeepCopy()

	if lm.Status.LinkStatus == nil {
		lmCopy.Status.LinkStatus = make(map[string][]networkv1.LinkStatus)
	}
	lmCopy.Status.LinkStatus[h.nodeName] = linkStatusList

	if _, err := h.lmClient.Update(lmCopy); err != nil {
		return err
	}

	return nil
}

func compareLinkStatusList(m, n []networkv1.LinkStatus) bool {
	if len(m) != len(n) {
		return false
	}

	for i, linkStatus := range m {
		if linkStatus != n[i] {
			return false
		}
	}

	return true
}

func (h Handler) syncLinkStatus(lm *networkv1.LinkMonitor) error {
	pattern := h.linkMonitor.GetPattern(lm.Name)
	links, err := h.linkMonitor.ScanLinks(pattern)
	if err != nil {
		return err
	}
	linkStatusList := make([]networkv1.LinkStatus, len(links))
	for i, link := range links {
		linkStatusList[i] = linkToLinkStatus(link)
	}

	return h.updateStatus(lm, linkStatusList)
}

// update mgmt vlanconfig when mgmt cluster link params change
func (h Handler) updateMgmtVlanConfig() error {
	mgmtVlanConfigName := utils.GetMgmtVlanConfigName(h.nodeName)
	vc, err := h.vcCache.Get(mgmtVlanConfigName)
	if err != nil {
		if apierrors.IsNotFound(err) {
			logrus.Infof("no VlanConfig found for mgmt cluster network")
			return nil
		}
		return fmt.Errorf("failed to get VlanConfig %s: %w", mgmtVlanConfigName, err)
	}

	mgmtIntfInfo, err := utils.GetMgmtBondInfo()
	if err != nil {
		logrus.Errorf("failed to get mgmt interface info: %v", err)
		return err
	}
	vcCopy := vc.DeepCopy()

	if !utils.BuildUpdatedVlanConfig(vcCopy, mgmtIntfInfo) {
		return nil
	}

	_, err = h.vcClient.Update(vcCopy)
	if err != nil {
		return fmt.Errorf("failed to update VlanConfig %s: %w", vcCopy.Name, err)
	}

	logrus.Infof("updated VlanConfig %s with new info: MTU=%d, BondMode=%s, NICs=%v", vcCopy.Name, vcCopy.Spec.Uplink.LinkAttrs.MTU, vcCopy.Spec.Uplink.BondOptions.Mode, vcCopy.Spec.Uplink.NICs)
	return nil
}
