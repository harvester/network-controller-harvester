package iface

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"

	"github.com/containernetworking/plugins/pkg/netlinksafe"
	"github.com/sirupsen/logrus"
	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"

	"github.com/harvester/harvester-network-controller/pkg/utils"
)

// A HostNetworkConfig (HNC) on VLAN 0 (untagged) or native VLAN 1 places its addresses
// directly on the cluster network bridge (e.g. cn-br) instead of creating cn-br.1.
//
// The bridge's own port carries VLAN 1 as "PVID Egress Untagged", so the bridge
// removes the VLAN 1 tag before handing frames to the host. They arrive on the
// bridge, never on an 802.1Q cn-br.1. Placing the addresses on the bridge makes
// host-bound and forwarded traffic (e.g. RWX VIPs after kube-proxy DNAT) enter on
// the interface that owns the subnet, so reverse-path filtering accepts it.
//
// The bridge is shared with the host: in a VLAN-tagged management install mgmt-br
// has no address, but it is still configured by the OS, and other components may
// place addresses on it. Any HNC interface, bridge or VLAN subinterface, also holds
// addresses the HNC does not own, such as RWX VIPs announced by kube-vip. The agent
// therefore only ever removes addresses it placed itself, recorded in ownedAddrs.

var (
	// ErrNativeVlanNotUntagged means the bridge's own port does not carry the native
	// VLAN as PVID egress untagged, so untagged or VLAN 1 frames would not reach it.
	ErrNativeVlanNotUntagged = errors.New("bridge does not carry the native VLAN as PVID egress untagged on its own port")
	// ErrForeignHostAddress means the shared bridge holds addresses the HNC does not own.
	ErrForeignHostAddress = errors.New("bridge holds addresses not owned by the HostNetworkConfig")
)

// ownedAddrs records, per shared bridge, the IPs the agent placed on it.
var ownedAddrs = newAddrRegistry()

type addrRegistry struct {
	mu sync.Mutex
	m  map[string]map[string]struct{} // link name -> IP string
}

func newAddrRegistry() *addrRegistry {
	return &addrRegistry{m: make(map[string]map[string]struct{})}
}

// ipKey normalizes an IP or CIDR to its IP string; it returns "" if unparsable.
func ipKey(ipOrCIDR string) string {
	if ip, _, err := net.ParseCIDR(ipOrCIDR); err == nil {
		return ip.String()
	}
	if ip := net.ParseIP(ipOrCIDR); ip != nil {
		return ip.String()
	}
	return ""
}

func (r *addrRegistry) add(linkName string, ipsOrCIDRs ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range ipsOrCIDRs {
		key := ipKey(s)
		if key == "" {
			continue
		}
		if r.m[linkName] == nil {
			r.m[linkName] = make(map[string]struct{})
		}
		r.m[linkName][key] = struct{}{}
	}
}

func (r *addrRegistry) has(linkName string, ip net.IP) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.m[linkName][ip.String()]
	return ok
}

func (r *addrRegistry) remove(linkName string, ip net.IP) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m[linkName], ip.String())
	if len(r.m[linkName]) == 0 {
		delete(r.m, linkName)
	}
}

func (r *addrRegistry) forget(linkName string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.m, linkName)
}

func (r *addrRegistry) list(linkName string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	ips := make([]string, 0, len(r.m[linkName]))
	for ip := range r.m[linkName] {
		ips = append(ips, ip)
	}
	sort.Strings(ips)
	return ips
}

// AdoptHostAddresses records IPs or CIDRs as owned by the HNC on its host interface.
// The controller calls it with the addresses reported in the HNC status, so that
// after an agent restart it can still recognize and clean up its own addresses.
func AdoptHostAddresses(linkName string, ipsOrCIDRs ...string) {
	ownedAddrs.add(linkName, ipsOrCIDRs...)
}

// isManagedAddr reports whether an address is one the agent ignores entirely:
// link-local addresses are created by the kernel, not by an HNC.
func isManagedAddr(addr netlink.Addr) bool {
	return addr.IP != nil && !addr.IP.IsLinkLocalUnicast() && !addr.IP.IsLoopback()
}

// HasOwnedHostAddress reports whether link currently holds an address the HNC owns,
// i.e. the HNC is already set up on this shared bridge.
func HasOwnedHostAddress(link netlink.Link) (bool, error) {
	addrs, err := netlinksafe.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return false, fmt.Errorf("list addresses of %s: %w", link.Attrs().Name, err)
	}
	for _, addr := range addrs {
		if ownedAddrs.has(link.Attrs().Name, addr.IP) {
			return true, nil
		}
	}
	return false, nil
}

// ForeignHostAddresses lists addresses on link that the HNC does not own. On a
// shared bridge, a foreign address (e.g. the management IP of an untagged install)
// means the HNC would share an interface, and likely a subnet, with the host.
//
// Unless strict is set, IPv6 addresses the kernel autoconfigured from router
// advertisements (not permanent) are not counted: they appear on any IPv6-enabled
// bridge on a network with a router, and say nothing about host ownership.
func ForeignHostAddresses(link netlink.Link, strict bool) ([]string, error) {
	addrs, err := netlinksafe.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return nil, fmt.Errorf("list addresses of %s: %w", link.Attrs().Name, err)
	}
	var foreign []string
	for _, addr := range addrs {
		if !isManagedAddr(addr) || ownedAddrs.has(link.Attrs().Name, addr.IP) {
			continue
		}
		if !strict && addr.IP.To4() == nil && addr.Flags&unix.IFA_F_PERMANENT == 0 {
			continue
		}
		foreign = append(foreign, addr.IPNet.String())
	}
	return foreign, nil
}

// EnsureHostInterface ensures the interface that holds the HNC's addresses and
// returns it: the bridge itself for native VLAN 1, otherwise a VLAN subinterface.
func (l *Link) EnsureHostInterface(vid uint16) (netlink.Link, error) {
	if !utils.IsNativeHostNetworkVlan(vid) {
		if err := l.CreateVlanSubInterface(vid); err != nil {
			return nil, err
		}
		name := utils.GetClusterNetworkBrVlanDevice(l.Attrs().Name, vid)
		link, err := netlink.LinkByName(name)
		if err != nil {
			return nil, fmt.Errorf("find vlan subinterface %s: %w", name, err)
		}
		return link, nil
	}

	native, err := l.isNativeVlan(vid)
	if err != nil {
		return nil, err
	}
	if !native {
		return nil, fmt.Errorf("%s: %w", l.Attrs().Name, ErrNativeVlanNotUntagged)
	}
	// Only VLAN 1 ever had a subinterface (<bridge>.1); untagged HNCs are new.
	if vid == defaultPVID {
		if err := l.removeLegacyVlanSubInterface(vid); err != nil {
			return nil, err
		}
	}
	// The bridge is normally up already; it is the cluster network's own device.
	if err := netlink.LinkSetUp(l); err != nil {
		return nil, fmt.Errorf("set bridge %s up: %w", l.Attrs().Name, err)
	}
	link, err := netlink.LinkByName(l.Attrs().Name)
	if err != nil {
		return nil, fmt.Errorf("find bridge %s: %w", l.Attrs().Name, err)
	}
	return link, nil
}

// RemoveHostInterface undoes EnsureHostInterface. For native VLAN 1 it removes only
// the addresses the HNC owns and leaves the bridge alone.
func (l *Link) RemoveHostInterface(vid uint16) error {
	if !utils.IsNativeHostNetworkVlan(vid) {
		if err := l.DelVlanSubInterface(vid); err != nil {
			return err
		}
		// Its addresses went with the interface; forget them.
		ownedAddrs.forget(utils.GetClusterNetworkBrVlanDevice(l.Attrs().Name, vid))
		return nil
	}

	link, err := netlink.LinkByName(l.Attrs().Name)
	if err != nil {
		if errors.As(err, &netlink.LinkNotFoundError{}) {
			return nil
		}
		return fmt.Errorf("find bridge %s: %w", l.Attrs().Name, err)
	}
	addrs, err := netlinksafe.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return fmt.Errorf("list addresses of %s: %w", link.Attrs().Name, err)
	}
	for _, addr := range addrs {
		if !ownedAddrs.has(link.Attrs().Name, addr.IP) {
			continue
		}
		if err := netlink.AddrDel(link, &addr); err != nil && !isAddrNotFound(err) {
			return fmt.Errorf("delete address %s from %s: %w", addr.IPNet, link.Attrs().Name, err)
		}
		ownedAddrs.remove(link.Attrs().Name, addr.IP)
	}
	// Forget owned addresses that were no longer on the bridge, e.g. flushed by the OS.
	for _, ip := range ownedAddrs.list(link.Attrs().Name) {
		ownedAddrs.remove(link.Attrs().Name, net.ParseIP(ip))
	}
	return nil
}

// isNativeVlan reports whether frames of vid reach the host untagged on the bridge:
// for VLAN 1, the bridge's own port carries VLAN 1 as PVID egress untagged; for
// untagged (0), it carries some VLAN as PVID egress untagged, the one untagged frames
// are assigned to.
func (l *Link) isNativeVlan(vid uint16) (bool, error) {
	vlans, err := netlinksafe.BridgeVlanList()
	if err != nil {
		return false, fmt.Errorf("list bridge vlans: %w", err)
	}
	for _, v := range vlans[int32(l.Attrs().Index)] { //nolint:gosec
		if vid == minVlanID && v.PortVID() {
			return v.EngressUntag(), nil
		}
		if v.Vid == vid {
			return v.PortVID() && v.EngressUntag(), nil
		}
	}
	return false, nil
}

// removeLegacyVlanSubInterface deletes an 802.1Q <bridge>.<vid> left by releases that
// created one for native VLAN 1. It never received native VLAN 1 traffic, and keeping
// it would put the HNC subnet on two interfaces. It is only deleted if every address
// on it is owned by the HNC (adopted from the HNC status), so an interface created by
// anything else, such as the OS, is left alone.
func (l *Link) removeLegacyVlanSubInterface(vid uint16) error {
	name := utils.GetClusterNetworkBrVlanDevice(l.Attrs().Name, vid)
	link, err := netlink.LinkByName(name)
	if err != nil {
		if errors.As(err, &netlink.LinkNotFoundError{}) {
			return nil
		}
		return fmt.Errorf("find %s: %w", name, err)
	}
	vlan, ok := link.(*netlink.Vlan)
	if !ok || vlan.ParentIndex != l.Attrs().Index || vlan.VlanId != int(vid) {
		return fmt.Errorf("%s exists but is not the VLAN %d subinterface of %s; remove it manually", name, vid, l.Attrs().Name)
	}
	addrs, err := netlinksafe.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return fmt.Errorf("list addresses of %s: %w", name, err)
	}
	for _, addr := range addrs {
		if isManagedAddr(addr) && !ownedAddrs.has(l.Attrs().Name, addr.IP) {
			return fmt.Errorf("legacy %s holds %s, which the HostNetworkConfig does not own; remove it manually", name, addr.IPNet)
		}
	}
	if err := netlink.LinkDel(link); err != nil {
		return fmt.Errorf("delete legacy %s: %w", name, err)
	}
	logrus.Infof("deleted legacy VLAN 1 subinterface %s; its addresses now live on %s", name, l.Attrs().Name)
	return nil
}

// hostLink returns the HNC's host interface for vid.
func (l *Link) hostLink(vid uint16) (netlink.Link, error) {
	name := utils.GetHostNetworkDevice(l.Attrs().Name, vid)
	link, err := netlink.LinkByName(name)
	if err != nil {
		return nil, fmt.Errorf("find host network interface %s for vid %d: %w", name, vid, err)
	}
	return link, nil
}
