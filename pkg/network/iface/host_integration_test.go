//go:build linux && integration

package iface

import (
	"fmt"
	"io"
	"net"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
	"golang.org/x/sys/unix"
)

// These tests use disposable network namespaces. They require CAP_SYS_ADMIN
// and CAP_NET_ADMIN; scripts/test-network runs them in an isolated container.
func TestHostInterfaceTraffic(t *testing.T) {
	for _, tc := range []struct {
		name       string
		vid        uint16
		management bool
		tagged     bool
		kind       string
	}{
		{name: "native VLAN 1", vid: 1, kind: "macvlan"},
		{name: "native VLAN 1 with management", vid: 1, management: true, kind: "macvlan"},
		{name: "tagged VLAN 1", vid: 1, tagged: true, kind: "vlan"},
		{name: "VLAN 2011", vid: 2011, kind: "vlan"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := lockNetworkNS(t)
			defer restore()
			host := newNetworkNS(t)
			guest := newNetworkNS(t)
			backend := newNetworkNS(t)
			require.NoError(t, netns.Set(host))
			setNetSysctl(t, "ip_forward", "1")
			setNetSysctl(t, "conf/all/rp_filter", "2")
			setNetSysctl(t, "conf/default/rp_filter", "2")
			br := testHostBridge(t)
			addHostPeer(t, br, guest, "guest", tc.vid)
			addHostPeer(t, br, backend, "backend", tc.vid)
			if tc.tagged {
				require.NoError(t, netlink.BridgeVlanAdd(br, tc.vid, false, false, true, false))
			}
			if tc.management {
				addHostAddress(t, br, "10.0.11.1/24")
				listenHost(t, "10.0.11.1")
			}
			before, err := netlink.BridgeVlanList()
			require.NoError(t, err)
			link := NewLink(br)
			require.NoError(t, link.AddBridgeVlanSelf(tc.vid))
			require.NoError(t, link.CreateHostInterface(tc.vid))
			child, err := netlink.LinkByName(fmt.Sprintf("test-br.%d", tc.vid))
			require.NoError(t, err)
			require.Equal(t, tc.kind, child.Type())
			require.NoError(t, netlink.LinkSetDown(child))
			require.NoError(t, link.CreateHostInterface(tc.vid))
			require.NoError(t, link.SetIPAddress("192.168.100.240/24", tc.vid))
			addHostAddress(t, child, "192.168.100.224/32")
			addHostAddress(t, child, "fd00:100::240/64")
			listenHost(t, "192.168.100.224")
			listenHost(t, "fd00:100::240")
			require.NoError(t, link.CreateHostInterface(tc.vid))
			again, err := netlink.LinkByName(child.Attrs().Name)
			require.NoError(t, err)
			require.Equal(t, child.Attrs().Index, again.Attrs().Index)

			require.NoError(t, netns.Set(backend))
			configureHostPeer(t, "192.168.100.5/24")
			listenHost(t, "192.168.100.5")
			require.NoError(t, netns.Set(guest))
			eth := configureHostPeer(t, "192.168.100.16/24")
			addHostAddress(t, eth, "fd00:100::16/64")
			// Force the backend connection through the RWX host, exercising the
			// same ingress/source validation as a packet after Service DNAT.
			require.NoError(t, netlink.RouteAdd(&netlink.Route{
				LinkIndex: eth.Attrs().Index,
				Dst:       &net.IPNet{IP: net.ParseIP("192.168.100.5"), Mask: net.CIDRMask(32, 32)},
				Gw:        net.ParseIP("192.168.100.224"),
			}))
			checkHostTraffic(t, "192.168.100.224")
			checkHostTraffic(t, "fd00:100::240")
			checkHostTraffic(t, "192.168.100.5")
			if tc.management {
				addHostAddress(t, eth, "10.0.11.16/24")
				checkHostTraffic(t, "10.0.11.1")
			}

			require.NoError(t, netns.Set(host))
			require.NoError(t, link.DeleteHostInterface(tc.vid))
			require.NoError(t, link.DeleteHostInterface(tc.vid))
			require.NoError(t, link.DelBridgeVlanSelf(tc.vid))
			_, err = netlink.LinkByName(child.Attrs().Name)
			assert.ErrorAs(t, err, &netlink.LinkNotFoundError{})
			after, err := netlink.BridgeVlanList()
			require.NoError(t, err)
			assert.Equal(t, before, after, "cleanup must preserve bridge and port VLANs")
			if tc.management {
				require.NoError(t, netns.Set(guest))
				checkHostTraffic(t, "10.0.11.1")
			}
		})
	}
}

func TestHostInterfaceLegacyVLAN(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	host := newNetworkNS(t)
	guest := newNetworkNS(t)
	require.NoError(t, netns.Set(host))
	setNetSysctl(t, "ip_forward", "1")
	setNetSysctl(t, "conf/all/rp_filter", "2")
	setNetSysctl(t, "conf/default/rp_filter", "2")
	br := testHostBridge(t)
	addHostPeer(t, br, guest, "guest", 1)
	require.NoError(t, netns.Set(guest))
	configureHostPeer(t, "192.168.100.16/24")
	require.NoError(t, netns.Set(host))
	legacy := &netlink.Vlan{
		LinkAttrs: netlink.LinkAttrs{Name: "test-br.1", ParentIndex: br.Index},
		VlanId:    1,
	}
	require.NoError(t, netlink.LinkAdd(legacy))
	require.NoError(t, netlink.LinkSetUp(legacy))
	addHostAddress(t, legacy, "192.168.100.240/24")
	// Before the fix, native packets enter the unnumbered parent bridge,
	// while the reverse route belongs to .1. Linux rejects this source.
	_, err := netlink.RouteGetWithOptions(net.ParseIP("192.168.100.5"), &netlink.RouteGetOptions{
		Iif: br.Name, SrcAddr: net.ParseIP("192.168.100.16"),
	})
	require.ErrorIs(t, err, unix.EXDEV)
	link := NewLink(br)
	require.ErrorContains(t, link.CreateHostInterface(1), "recreate its HostNetworkConfig")
	unchanged, err := netlink.LinkByName(legacy.Name)
	require.NoError(t, err)
	assert.Equal(t, legacy.Index, unchanged.Attrs().Index)
	addresses, err := netlink.AddrList(unchanged, netlink.FAMILY_V4)
	require.NoError(t, err)
	require.Len(t, addresses, 1)
	assert.Equal(t, "192.168.100.240/24", addresses[0].IPNet.String())
	// Explicit HNC removal and recreation repairs the old interface safely.
	require.NoError(t, link.DeleteHostInterface(1))
	require.NoError(t, link.CreateHostInterface(1))
	current, err := netlink.LinkByName(legacy.Name)
	require.NoError(t, err)
	assert.Equal(t, "macvlan", current.Type())
	require.NoError(t, link.SetIPAddress("192.168.100.240/24", 1))
	_, err = netlink.RouteGetWithOptions(net.ParseIP("192.168.100.5"), &netlink.RouteGetOptions{
		Iif: current.Attrs().Name, SrcAddr: net.ParseIP("192.168.100.16"),
	})
	require.NoError(t, err, "native traffic must pass source validation on the HNC interface")
}

func lockNetworkNS(t *testing.T) func() {
	t.Helper()
	runtime.LockOSThread()
	original, err := netns.Get()
	require.NoError(t, err)
	return func() {
		require.NoError(t, netns.Set(original))
		require.NoError(t, original.Close())
		runtime.UnlockOSThread()
	}
}

func newNetworkNS(t *testing.T) netns.NsHandle {
	t.Helper()
	ns, err := netns.New()
	require.NoError(t, err, "run with scripts/test-network")
	t.Cleanup(func() { assert.NoError(t, ns.Close()) })
	lo, err := netlink.LinkByName("lo")
	require.NoError(t, err)
	require.NoError(t, netlink.LinkSetUp(lo))
	return ns
}

func testHostBridge(t *testing.T) *netlink.Bridge {
	t.Helper()
	filtering := true
	br := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: "test-br"}, VlanFiltering: &filtering}
	require.NoError(t, netlink.LinkAdd(br))
	require.NoError(t, netlink.LinkSetUp(br))
	return br
}

func addHostPeer(t *testing.T, br *netlink.Bridge, peer netns.NsHandle, name string, vid uint16) {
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

func configureHostPeer(t *testing.T, cidr string) netlink.Link {
	t.Helper()
	eth, err := netlink.LinkByName("eth0")
	require.NoError(t, err)
	require.NoError(t, netlink.LinkSetUp(eth))
	addHostAddress(t, eth, cidr)
	return eth
}

func addHostAddress(t *testing.T, link netlink.Link, cidr string) {
	t.Helper()
	addr, err := netlink.ParseAddr(cidr)
	require.NoError(t, err)
	addr.Flags = unix.IFA_F_NODAD
	require.NoError(t, netlink.AddrAdd(link, addr))
}

func setNetSysctl(t *testing.T, name, value string) {
	t.Helper()
	require.NoError(t, os.WriteFile("/proc/sys/net/ipv4/"+name, []byte(value), 0600))
}

func listenHost(t *testing.T, address string) {
	t.Helper()
	listener, err := net.Listen("tcp", net.JoinHostPort(address, "2049"))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, listener.Close()) })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err == nil {
				_, _ = io.Copy(conn, conn)
			}
			_ = conn.Close()
		}
	}()
}

func checkHostTraffic(t *testing.T, address string) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(address, "2049"), 3*time.Second)
	require.NoError(t, err)
	defer func() { assert.NoError(t, conn.Close()) }()
	require.NoError(t, conn.SetDeadline(time.Now().Add(3*time.Second)))
	_, err = conn.Write([]byte("rwx"))
	require.NoError(t, err)
	response := make([]byte, 3)
	_, err = io.ReadFull(conn, response)
	require.NoError(t, err)
	assert.Equal(t, "rwx", string(response))
}
