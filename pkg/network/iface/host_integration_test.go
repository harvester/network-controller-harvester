//go:build linux && integration

package iface

import (
	"context"
	"io"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

// These tests create disposable network namespaces and need CAP_NET_ADMIN and
// CAP_SYS_ADMIN over them. scripts/test-host-network runs them unprivileged inside
// a user namespace (unshare -rn), so they never touch the host's network.

const (
	hostIP    = "192.168.100.240/24"
	hostIP2   = "192.168.100.241/24"
	hostIP6   = "fd00:100::240/64"
	vipIP     = "192.168.100.224/32" // added by "kube-vip", not owned by the HNC
	guestIP   = "192.168.100.16/24"
	guestIP6  = "fd00:100::16/64"
	backendIP = "192.168.100.5/24"
	mgmtIP    = "10.0.11.1/24"
)

// Native VLAN 1: the HNC addresses go on the bridge, host-bound and forwarded traffic
// (the RWX VIP case) passes reverse-path filtering, and cleanup leaves the bridge,
// its VLANs and addresses the HNC does not own untouched.
func TestNativeVlanHostInterfaceTraffic(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	host, guest, backend := newNetworkNS(t), newNetworkNS(t), newNetworkNS(t)

	require.NoError(t, netns.Set(host))
	setNetSysctl(t, "ipv4/ip_forward", "1")
	setNetSysctl(t, "ipv4/conf/all/rp_filter", "2")
	setNetSysctl(t, "ipv4/conf/default/rp_filter", "2")
	// The HNC adds addresses without IFA_F_NODAD; skip DAD so IPv6 is usable at once.
	setNetSysctl(t, "ipv6/conf/all/accept_dad", "0")
	setNetSysctl(t, "ipv6/conf/default/accept_dad", "0")
	br := testBridge(t)
	addPort(t, br, guest, "guest", 1)
	addPort(t, br, backend, "backend", 1)
	before, err := netlink.BridgeVlanList()
	require.NoError(t, err)

	link := NewLink(br)
	require.NoError(t, link.AddBridgeVlanSelf(1))
	hostLink, err := link.EnsureHostInterface(1)
	require.NoError(t, err)
	assert.Equal(t, br.Index, hostLink.Attrs().Index, "native VLAN 1 must use the bridge itself")
	_, err = netlink.LinkByName("test-br.1")
	assert.ErrorAs(t, err, &netlink.LinkNotFoundError{}, "no VLAN subinterface for native VLAN 1")

	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, hostIP6), 1))
	addAddr(t, br, vipIP)
	listen(t, "192.168.100.240")
	listen(t, "fd00:100::240")
	listen(t, "192.168.100.224")

	// Ensuring again is idempotent.
	again, err := link.EnsureHostInterface(1)
	require.NoError(t, err)
	assert.Equal(t, br.Index, again.Attrs().Index)

	require.NoError(t, netns.Set(backend))
	configurePeer(t, backendIP)
	listen(t, "192.168.100.5")

	require.NoError(t, netns.Set(guest))
	eth := configurePeer(t, guestIP)
	addAddr(t, eth, guestIP6)
	// Force guest -> backend through the host, like Service DNAT does for the RWX VIP.
	require.NoError(t, netlink.RouteAdd(&netlink.Route{
		LinkIndex: eth.Attrs().Index,
		Dst:       &net.IPNet{IP: net.ParseIP("192.168.100.5"), Mask: net.CIDRMask(32, 32)},
		Gw:        net.ParseIP("192.168.100.224"),
	}))
	checkTCP(t, "192.168.100.240")
	checkTCP(t, "fd00:100::240")
	checkTCP(t, "192.168.100.224")
	checkTCP(t, "192.168.100.5") // forwarded by the host

	require.NoError(t, netns.Set(host))
	// Changing the static IP removes the old HNC address but not the VIP.
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP2, hostIP6), 1))
	assert.ElementsMatch(t, []string{hostIP2, hostIP6, vipIP}, globalAddrs(t, br))

	require.NoError(t, link.RemoveHostInterface(1))
	require.NoError(t, link.RemoveHostInterface(1), "removal is idempotent")
	require.NoError(t, link.DelBridgeVlanSelf(1))
	_, err = netlink.LinkByIndex(br.Index)
	require.NoError(t, err, "the bridge must survive")
	assert.ElementsMatch(t, []string{vipIP}, globalAddrs(t, br), "only HNC addresses are removed")
	after, err := netlink.BridgeVlanList()
	require.NoError(t, err)
	assert.Equal(t, before, after, "bridge and port VLANs are unchanged")
}

// A host address on the bridge (e.g. a management IP) is never removed as stale and
// is reported as foreign until the HNC is set up.
func TestNativeVlanKeepsHostAddresses(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))
	br := testBridge(t)
	addAddr(t, br, mgmtIP)
	link := NewLink(br)

	foreign, err := ForeignHostAddresses(br, false)
	require.NoError(t, err)
	assert.Equal(t, []string{mgmtIP}, foreign)
	established, err := HasOwnedHostAddress(br)
	require.NoError(t, err)
	assert.False(t, established)

	_, err = link.EnsureHostInterface(1)
	require.NoError(t, err)
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, ""), 1))
	require.NoError(t, link.SetIPAddress(hostIP2, 1))
	assert.ElementsMatch(t, []string{mgmtIP, hostIP2}, globalAddrs(t, br))
	established, err = HasOwnedHostAddress(br)
	require.NoError(t, err)
	assert.True(t, established)

	require.NoError(t, link.RemoveHostInterface(1))
	assert.ElementsMatch(t, []string{mgmtIP}, globalAddrs(t, br))
}

// After an agent restart, the controller adopts the addresses from the HNC status, so
// cleanup still recognizes them.
func TestNativeVlanAdoptsAddressesAfterRestart(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))
	br := testBridge(t)
	addAddr(t, br, hostIP) // applied before the "restart"
	addAddr(t, br, mgmtIP)
	link := NewLink(br)

	AdoptHostAddresses(br.Name, hostIP)
	foreign, err := ForeignHostAddresses(br, false)
	require.NoError(t, err)
	assert.Equal(t, []string{mgmtIP}, foreign)

	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP2, ""), 1))
	assert.ElementsMatch(t, []string{mgmtIP, hostIP2}, globalAddrs(t, br), "old HNC address is stale, mgmt IP is not")
}

// An 802.1Q <bridge>.1 from older releases is replaced when it only holds HNC
// addresses, and left alone otherwise.
func TestNativeVlanLegacySubInterface(t *testing.T) {
	for _, tc := range []struct {
		name    string
		adopt   bool
		deleted bool
	}{
		{name: "owned addresses", adopt: true, deleted: true},
		{name: "foreign addresses", adopt: false, deleted: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := lockNetworkNS(t)
			defer restore()
			require.NoError(t, netns.Set(newNetworkNS(t)))
			br := testBridge(t)
			legacy := &netlink.Vlan{LinkAttrs: netlink.LinkAttrs{Name: "test-br.1", ParentIndex: br.Index}, VlanId: 1}
			require.NoError(t, netlink.LinkAdd(legacy))
			require.NoError(t, netlink.LinkSetUp(legacy))
			addAddr(t, legacy, hostIP)
			if tc.adopt {
				AdoptHostAddresses(br.Name, hostIP)
			}

			_, err := NewLink(br).EnsureHostInterface(1)
			_, findErr := netlink.LinkByName(legacy.Name)
			if tc.deleted {
				require.NoError(t, err)
				assert.ErrorAs(t, findErr, &netlink.LinkNotFoundError{})
				return
			}
			require.ErrorContains(t, err, "does not own")
			require.NoError(t, findErr, "a subinterface with foreign addresses is kept")
		})
	}
}

// If the bridge's own port does not carry VLAN 1 as PVID egress untagged, native
// VLAN 1 frames would not reach the bridge, so the HNC is refused.
func TestNativeVlanRequiresUntaggedPVID(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))
	br := testBridge(t)
	require.NoError(t, netlink.BridgeVlanDel(br, 1, true, true, true, false))
	require.NoError(t, netlink.BridgeVlanAdd(br, 1, false, false, true, false))

	_, err := NewLink(br).EnsureHostInterface(1)
	require.ErrorIs(t, err, ErrNativeVlanNotUntagged)
}

// Other VLANs keep using VLAN subinterfaces; cleanup only removes the HNC's own addresses.
func TestTaggedVlanUsesSubInterface(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))
	br := testBridge(t)
	link := NewLink(br)
	require.NoError(t, link.AddBridgeVlanSelf(2011))

	sub, err := link.EnsureHostInterface(2011)
	require.NoError(t, err)
	require.Equal(t, "test-br.2011", sub.Attrs().Name)
	require.Equal(t, "vlan", sub.Type())
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, ""), 2011))
	addAddr(t, sub, vipIP) // kube-vip announcing an RWX VIP on the HNC interface

	// Every reconcile reapplies the same IP; the VIP must survive it.
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, ""), 2011))
	assert.ElementsMatch(t, []string{hostIP, vipIP}, globalAddrs(t, sub))

	// An IP change removes the HNC's old address only.
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP2, ""), 2011))
	assert.ElementsMatch(t, []string{hostIP2, vipIP}, globalAddrs(t, sub))

	// After an agent restart, the controller adopts the address from the HNC status,
	// so a later IP change still removes it.
	ownedAddrs = newAddrRegistry()
	AdoptHostAddresses(sub.Attrs().Name, hostIP2)
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, ""), 2011))
	assert.ElementsMatch(t, []string{hostIP, vipIP}, globalAddrs(t, sub))

	require.NoError(t, link.RemoveHostInterface(2011))
	_, err = netlink.LinkByName("test-br.2011")
	assert.ErrorAs(t, err, &netlink.LinkNotFoundError{})
}

func staticIPs(v4, v6 string) *MultiFamilyIPWithLease {
	ips := &networkv1.MultiFamilyIP{}
	if v4 != "" {
		a := networkv1.IPAddr(v4)
		ips.IPv4 = &a
	}
	if v6 != "" {
		a := networkv1.IPAddr(v6)
		ips.IPv6 = &a
	}
	return NewMultiFamilyIPWithLeaseFromStaticIPs(ips)
}

func lockNetworkNS(t *testing.T) func() {
	t.Helper()
	runtime.LockOSThread()
	original, err := netns.Get()
	require.NoError(t, err)
	ownedAddrs = newAddrRegistry() // isolate tests from each other
	return func() {
		assert.NoError(t, netns.Set(original))
		assert.NoError(t, original.Close())
		runtime.UnlockOSThread()
	}
}

func newNetworkNS(t *testing.T) netns.NsHandle {
	t.Helper()
	ns, err := netns.New()
	require.NoError(t, err, "run with scripts/test-host-network")
	t.Cleanup(func() { assert.NoError(t, ns.Close()) })
	lo, err := netlink.LinkByName("lo")
	require.NoError(t, err)
	require.NoError(t, netlink.LinkSetUp(lo))
	return ns
}

func testBridge(t *testing.T) *netlink.Bridge {
	t.Helper()
	filtering := true
	br := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: "test-br"}, VlanFiltering: &filtering}
	require.NoError(t, netlink.LinkAdd(br))
	require.NoError(t, netlink.LinkSetUp(br))
	l, err := netlink.LinkByName(br.Name)
	require.NoError(t, err)
	return l.(*netlink.Bridge)
}

// addPort adds a veth bridge port whose peer, eth0, lives in the peer namespace.
func addPort(t *testing.T, br *netlink.Bridge, peer netns.NsHandle, name string, vid uint16) {
	t.Helper()
	port := &netlink.Veth{
		LinkAttrs: netlink.LinkAttrs{Name: name, MasterIndex: br.Index},
		PeerName:  "eth0", PeerNamespace: netlink.NsFd(peer),
	}
	require.NoError(t, netlink.LinkAdd(port))
	if vid != defaultPVID {
		require.NoError(t, netlink.BridgeVlanDel(port, defaultPVID, true, true, false, true))
		require.NoError(t, netlink.BridgeVlanAdd(port, vid, true, true, false, true))
	}
	require.NoError(t, netlink.LinkSetUp(port))
}

func configurePeer(t *testing.T, cidr string) netlink.Link {
	t.Helper()
	eth, err := netlink.LinkByName("eth0")
	require.NoError(t, err)
	require.NoError(t, netlink.LinkSetUp(eth))
	addAddr(t, eth, cidr)
	return eth
}

func addAddr(t *testing.T, link netlink.Link, cidr string) {
	t.Helper()
	addr, err := netlink.ParseAddr(cidr)
	require.NoError(t, err)
	addr.Flags = unix.IFA_F_NODAD
	require.NoError(t, netlink.AddrAdd(link, addr))
}

func globalAddrs(t *testing.T, link netlink.Link) []string {
	t.Helper()
	addrs, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	require.NoError(t, err)
	var out []string
	for _, a := range addrs {
		if isManagedAddr(a) {
			out = append(out, a.IPNet.String())
		}
	}
	return out
}

func setNetSysctl(t *testing.T, name, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile("/proc/sys/net/"+name, []byte(value), 0o600))
}

// listen accepts TCP connections on ip:8080 in the current namespace and echoes "ok".
// It binds with IP_FREEBIND: an IPv6 address stays tentative until the bridge has
// carrier, which depends on when the peer namespaces bring their veths up.
func listen(t *testing.T, ip string) {
	t.Helper()
	lc := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var sockErr error
		err := c.Control(func(fd uintptr) {
			if net.ParseIP(ip).To4() != nil {
				sockErr = unix.SetsockoptInt(int(fd), unix.SOL_IP, unix.IP_FREEBIND, 1)
			} else {
				sockErr = unix.SetsockoptInt(int(fd), unix.SOL_IPV6, unix.IPV6_FREEBIND, 1)
			}
		})
		if err != nil {
			return err
		}
		return sockErr
	}}
	ln, err := lc.Listen(context.Background(), "tcp", net.JoinHostPort(ip, "8080"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "ok")
			_ = c.Close()
		}
	}()
}

func checkTCP(t *testing.T, ip string) {
	t.Helper()
	var lastErr error
	for i := 0; i < 20; i++ { // allow neighbor discovery to settle
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, "8080"), time.Second)
		if err == nil {
			b, _ := io.ReadAll(c)
			_ = c.Close()
			require.Equal(t, "ok", strings.TrimSpace(string(b)), "reply from %s", ip)
			return
		}
		lastErr = err
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("connect to %s: %v", ip, lastErr)
}

// Untagged (VLAN 0) uses the bridge like native VLAN 1, and only the HNC's own
// addresses are removed.
func TestNativeVlanUntaggedHostInterface(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))
	br := testBridge(t)
	addAddr(t, br, vipIP)
	link := NewLink(br)
	before, err := netlink.BridgeVlanList()
	require.NoError(t, err)

	require.NoError(t, link.AddBridgeVlanSelf(0))
	hostLink, err := link.EnsureHostInterface(0)
	require.NoError(t, err)
	assert.Equal(t, br.Index, hostLink.Attrs().Index, "untagged must use the bridge itself")
	_, err = netlink.LinkByName("test-br.0")
	assert.ErrorAs(t, err, &netlink.LinkNotFoundError{})

	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP, ""), 0))
	require.NoError(t, link.SetMultiFamilyIPAddresses(staticIPs(hostIP2, ""), 0))
	assert.ElementsMatch(t, []string{hostIP2, vipIP}, globalAddrs(t, br))

	require.NoError(t, link.RemoveHostInterface(0))
	require.NoError(t, link.DelBridgeVlanSelf(0))
	assert.ElementsMatch(t, []string{vipIP}, globalAddrs(t, br))
	after, err := netlink.BridgeVlanList()
	require.NoError(t, err)
	assert.Equal(t, before, after, "bridge VLANs are unchanged")
}

// Untagged needs some PVID egress untagged VLAN on the bridge's own port, not
// necessarily VLAN 1; VLAN 1 needs VLAN 1 to be it.
func TestNativeVlanUntaggedPVID(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(t *testing.T, br *netlink.Bridge)
		untaggedOK bool
		vlan1OK    bool
	}{
		{name: "default PVID 1", setup: func(*testing.T, *netlink.Bridge) {}, untaggedOK: true, vlan1OK: true},
		{
			name: "PVID moved to VLAN 5",
			setup: func(t *testing.T, br *netlink.Bridge) {
				require.NoError(t, netlink.BridgeVlanDel(br, 1, true, true, true, false))
				require.NoError(t, netlink.BridgeVlanAdd(br, 5, true, true, true, false))
			},
			untaggedOK: true,
		},
		{
			name: "no PVID",
			setup: func(t *testing.T, br *netlink.Bridge) {
				require.NoError(t, netlink.BridgeVlanDel(br, 1, true, true, true, false))
				require.NoError(t, netlink.BridgeVlanAdd(br, 1, false, false, true, false))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := lockNetworkNS(t)
			defer restore()
			require.NoError(t, netns.Set(newNetworkNS(t)))
			br := testBridge(t)
			tc.setup(t, br)
			link := NewLink(br)

			_, err := link.EnsureHostInterface(0)
			if tc.untaggedOK {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrNativeVlanNotUntagged)
			}
			_, err = link.EnsureHostInterface(1)
			if tc.vlan1OK {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, ErrNativeVlanNotUntagged)
			}
		})
	}
}
