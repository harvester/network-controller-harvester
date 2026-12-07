package iface

import (
	"errors"
	"fmt"

	"github.com/vishvananda/netlink"

	"github.com/harvester/harvester-network-controller/pkg/utils"
)

// CreateHostInterface ensures an HNC interface without changing native bridge traffic.
// Native VLAN 1 uses a macvlan because the bridge strips its tag before delivering
// packets to the host. Tagged VLANs use VLAN subinterfaces as usual.
func (l *Link) CreateHostInterface(vid uint16) error {
	wanted, err := l.hostInterface(vid)
	if err != nil {
		return err
	}

	link, err := netlink.LinkByName(wanted.Attrs().Name)
	if err != nil {
		var notFound netlink.LinkNotFoundError
		if !errors.As(err, &notFound) {
			return fmt.Errorf("find host interface %s: %w", wanted.Attrs().Name, err)
		}
		if err := netlink.LinkAdd(wanted); err != nil {
			return fmt.Errorf("create host interface %s: %w", wanted.Attrs().Name, err)
		}
		link = wanted
	}

	if err := checkHostInterface(link, wanted); err != nil {
		return err
	}
	if err := netlink.LinkSetUp(link); err != nil {
		return fmt.Errorf("set host interface %s up: %w", link.Attrs().Name, err)
	}
	return nil
}

// DeleteHostInterface removes the HNC interface, leaving the parent bridge intact.
// Legacy VLAN 1 subinterfaces can also be removed to allow explicit recreation.
func (l *Link) DeleteHostInterface(vid uint16) error {
	attrs := netlink.LinkAttrs{
		Name:        utils.GetClusterNetworkBrVlanDevice(l.Attrs().Name, vid),
		ParentIndex: l.Attrs().Index,
	}
	link, err := netlink.LinkByName(attrs.Name)
	if err != nil {
		var notFound netlink.LinkNotFoundError
		if errors.As(err, &notFound) {
			return nil
		}
		return fmt.Errorf("find host interface %s: %w", attrs.Name, err)
	}
	var wanted netlink.Link = &netlink.Vlan{LinkAttrs: attrs, VlanId: int(vid)}
	if vid == defaultPVID && link.Type() == "macvlan" {
		wanted = &netlink.Macvlan{LinkAttrs: attrs, Mode: netlink.MACVLAN_MODE_BRIDGE}
	}
	if err := checkHostInterface(link, wanted); err != nil {
		return err
	}
	if err := netlink.LinkDel(link); err != nil {
		return fmt.Errorf("delete host interface %s: %w", attrs.Name, err)
	}
	return nil
}

func (l *Link) hostInterface(vid uint16) (netlink.Link, error) {
	attrs := netlink.LinkAttrs{
		Name:        utils.GetClusterNetworkBrVlanDevice(l.Attrs().Name, vid),
		ParentIndex: l.Attrs().Index,
	}
	if vid != defaultPVID {
		return &netlink.Vlan{LinkAttrs: attrs, VlanId: int(vid)}, nil
	}

	vlans, err := netlink.BridgeVlanList()
	if err != nil {
		return nil, fmt.Errorf("read native VLAN on %s: %w", l.Attrs().Name, err)
	}
	for _, vlan := range vlans[int32(l.Attrs().Index)] { //nolint:gosec
		if vlan.Vid != vid {
			continue
		}
		if !vlan.EngressUntag() {
			return &netlink.Vlan{LinkAttrs: attrs, VlanId: int(vid)}, nil
		}
		if !vlan.PortVID() {
			return nil, fmt.Errorf("native VLAN %d on %s must also be its PVID", vid, l.Attrs().Name)
		}
		return &netlink.Macvlan{LinkAttrs: attrs, Mode: netlink.MACVLAN_MODE_BRIDGE}, nil
	}
	return nil, fmt.Errorf("bridge %s has no host VLAN %d", l.Attrs().Name, vid)
}

func checkHostInterface(link, wanted netlink.Link) error {
	if link.Type() != wanted.Type() || link.Attrs().ParentIndex != wanted.Attrs().ParentIndex {
		// Do not replace an existing interface: it may carry a DHCP lease, a VIP,
		// or management traffic. Old VLAN 1 HNCs need to be recreated explicitly.
		return fmt.Errorf("host interface %s conflicts with the required %s on parent %d; recreate its HostNetworkConfig",
			link.Attrs().Name, wanted.Type(), wanted.Attrs().ParentIndex)
	}
	switch actual := link.(type) {
	case *netlink.Vlan:
		if actual.VlanId != wanted.(*netlink.Vlan).VlanId {
			return fmt.Errorf("host interface %s has unexpected VLAN %d", actual.Name, actual.VlanId)
		}
	case *netlink.Macvlan:
		if actual.Mode != netlink.MACVLAN_MODE_BRIDGE {
			return fmt.Errorf("host interface %s has unexpected macvlan mode %d", actual.Name, actual.Mode)
		}
	}
	return nil
}
