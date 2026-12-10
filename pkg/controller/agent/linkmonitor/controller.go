package linkmonitor

import (
	"context"
	"fmt"
	"net"
	"reflect"

	ctlcorev1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
	"github.com/sirupsen/logrus"
	"github.com/vishvananda/netlink"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/config"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/network/iface"
	"github.com/harvester/harvester-network-controller/pkg/network/lldp"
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
	neighbors   *lldp.Manager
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

	// LLDP/CDP neighbor discovery on the physical NICs
	h.neighbors = lldp.NewManager(lldp.DialPacket, h.advertisement, func(_ string, owners []string) {
		for _, owner := range owners {
			h.lmController.Enqueue(owner)
		}
	})
	go h.neighbors.Start(ctx)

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
		h.neighbors.Set(lm.Name, nil)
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
	h.neighbors.Set(lm.Name, nil)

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

	for i := range m {
		if !reflect.DeepEqual(m[i], n[i]) {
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

	h.syncNeighbors(lm, links, linkStatusList)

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

// syncNeighbors starts or stops LLDP/CDP discovery on the physical NICs that
// the link monitor matches and copies the discovered neighbors into the status.
func (h Handler) syncNeighbors(lm *networkv1.LinkMonitor, links []netlink.Link, statusList []networkv1.LinkStatus) {
	mode := lm.Spec.GetNeighborDiscoveryMode()
	targets := map[string]lldp.Target{}
	if mode != networkv1.NeighborDiscoveryDisabled {
		for _, l := range links {
			if l.Type() == iface.TypeDevice {
				targets[l.Attrs().Name] = lldp.Target{
					Index:    l.Attrs().Index,
					Transmit: mode == networkv1.NeighborDiscoveryTransmitReceive,
				}
			}
		}
	}
	h.neighbors.Set(lm.Name, targets)

	for i := range statusList {
		if _, ok := targets[statusList[i].Name]; !ok {
			continue
		}
		if statusList[i].State == networkv1.LinkDown {
			h.neighbors.Flush(statusList[i].Name)
			continue
		}
		for _, n := range h.neighbors.Neighbors(statusList[i].Name) {
			statusList[i].Neighbors = append(statusList[i].Neighbors, neighborToStatus(n))
		}
	}
}

func neighborToStatus(n lldp.Neighbor) networkv1.LinkNeighbor {
	return networkv1.LinkNeighbor{
		Protocol:            networkv1.NeighborProtocol(n.Protocol),
		ChassisID:           n.ChassisID,
		SystemName:          n.SystemName,
		SystemDescription:   n.SystemDescription,
		PortID:              n.PortID,
		PortDescription:     n.PortDescription,
		ManagementAddresses: n.ManagementAddresses,
		VLAN:                n.VLAN,
		MTU:                 n.MTU,
		MAUType:             n.MAUType,
		Capabilities:        n.Capabilities,
	}
}

// advertisement describes this node on one NIC for LLDP transmit mode.
func (h Handler) advertisement(ifName string) (*lldp.Advertisement, error) {
	l, err := netlink.LinkByName(ifName)
	if err != nil {
		return nil, err
	}
	a := &lldp.Advertisement{
		ChassisID:  h.nodeName,
		PortName:   ifName,
		PortMAC:    l.Attrs().HardwareAddr,
		SystemName: h.nodeName,
		TTL:        lldp.TransmitTTL,
		MTU:        l.Attrs().MTU,
	}
	// A bond changes the MAC of its members; advertise the burned-in address.
	if len(l.Attrs().PermHWAddr) == 6 {
		a.PortMAC = l.Attrs().PermHWAddr
	}
	if node, err := h.nodeCache.Get(h.nodeName); err == nil {
		a.SystemDescription = node.Status.NodeInfo.OSImage
		if k := node.Status.NodeInfo.KernelVersion; k != "" {
			a.SystemDescription += " (kernel " + k + ")"
		}
		for _, addr := range node.Status.Addresses {
			if addr.Type == "InternalIP" {
				if ip := net.ParseIP(addr.Address); ip != nil && ip.To4() != nil {
					a.ManagementAddress = ip
					break
				}
			}
		}
	}
	return a, nil
}
