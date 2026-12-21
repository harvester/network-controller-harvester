//go:build linux && integration

package iface

import (
	"net"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"
)

// Management interface detection on a VLAN-tagged install (management IP and default
// route on mgmt-br.100) where a HostNetworkConfig on native VLAN 1 put its address on
// mgmt-br, which has the lowest ifindex, and another HNC uses mgmt-br.200.
func TestGetMgmtInterfaceWithHostNetworkConfigs(t *testing.T) {
	restore := lockNetworkNS(t)
	defer restore()
	require.NoError(t, netns.Set(newNetworkNS(t)))

	br := mgmtBridge(t)
	mgmt := mgmtVlan(t, br, 100, "10.0.100.21/24")
	mgmtVlan(t, br, 200, "10.0.200.21/24") // HNC on VLAN 200
	addAddr(t, br, "192.168.1.21/24")      // HNC on native VLAN 1 (option E)
	addDefaultRoute(t, mgmt, "10.0.100.1", 0)

	name, err := GetMgmtInterface("10.0.100.21", netlink.FAMILY_V4)
	require.NoError(t, err)
	assert.Equal(t, "mgmt-br.100", name, "node IP match")

	name, err = GetMgmtInterface("", 0)
	require.NoError(t, err)
	assert.Equal(t, "mgmt-br.100", name, "default route, not the lowest-indexed link with an address")

	_, err = GetMgmtInterface("10.9.9.9", netlink.FAMILY_V4)
	assert.ErrorContains(t, err, "no management interface found matching pivot IP")
}

func TestMgmtInterfaceFromDefaultRoute(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(t *testing.T, br *netlink.Bridge)
		want    string
		wantErr string
	}{
		{
			name: "untagged install",
			setup: func(t *testing.T, br *netlink.Bridge) {
				addAddr(t, br, "10.0.0.21/24")
				addDefaultRoute(t, br, "10.0.0.1", 0)
			},
			want: "mgmt-br",
		},
		{
			name: "lowest metric wins",
			setup: func(t *testing.T, br *netlink.Bridge) {
				mgmt := mgmtVlan(t, br, 100, "10.0.100.21/24")
				other := mgmtVlan(t, br, 200, "10.0.200.21/24")
				addDefaultRoute(t, other, "10.0.200.1", 200)
				addDefaultRoute(t, mgmt, "10.0.100.1", 100)
			},
			want: "mgmt-br.100",
		},
		{
			name: "same metric on two interfaces is ambiguous",
			setup: func(t *testing.T, br *netlink.Bridge) {
				addDefaultRoute(t, mgmtVlan(t, br, 100, "10.0.100.21/24"), "10.0.100.1", 100)
				// Like `ip route append`: the kernel rejects a plain second add.
				other := mgmtVlan(t, br, 200, "10.0.200.21/24")
				require.NoError(t, netlink.RouteAppend(&netlink.Route{
					LinkIndex: other.Attrs().Index, Gw: net.ParseIP("10.0.200.1"), Priority: 100,
				}))
			},
			wantErr: "via several interfaces",
		},
		{
			name: "default route via a non-management interface",
			setup: func(t *testing.T, _ *netlink.Bridge) {
				dummy := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "egress0"}}
				require.NoError(t, netlink.LinkAdd(dummy))
				require.NoError(t, netlink.LinkSetUp(dummy))
				addAddr(t, dummy, "172.16.0.2/24")
				addDefaultRoute(t, dummy, "172.16.0.1", 0)
			},
			wantErr: "not a management interface",
		},
		{
			name: "no default route",
			setup: func(t *testing.T, br *netlink.Bridge) {
				addAddr(t, br, "10.0.0.21/24")
			},
			wantErr: "no default route",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restore := lockNetworkNS(t)
			defer restore()
			require.NoError(t, netns.Set(newNetworkNS(t)))
			br := mgmtBridge(t)
			tc.setup(t, br)

			name, err := MgmtInterfaceFromDefaultRoute(netlink.FAMILY_V4)
			if tc.wantErr != "" {
				assert.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, name)
		})
	}
}

func mgmtBridge(t *testing.T) *netlink.Bridge {
	t.Helper()
	filtering := true
	br := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: "mgmt-br"}, VlanFiltering: &filtering}
	require.NoError(t, netlink.LinkAdd(br))
	require.NoError(t, netlink.LinkSetUp(br))
	l, err := netlink.LinkByName(br.Name)
	require.NoError(t, err)
	return l.(*netlink.Bridge)
}

func mgmtVlan(t *testing.T, br *netlink.Bridge, vid int, cidr string) netlink.Link {
	t.Helper()
	vlan := &netlink.Vlan{LinkAttrs: netlink.LinkAttrs{Name: "mgmt-br." + strconv.Itoa(vid), ParentIndex: br.Index}, VlanId: vid}
	require.NoError(t, netlink.LinkAdd(vlan))
	require.NoError(t, netlink.LinkSetUp(vlan))
	addAddr(t, vlan, cidr)
	return vlan
}

func addDefaultRoute(t *testing.T, link netlink.Link, gw string, metric int) {
	t.Helper()
	require.NoError(t, netlink.RouteAdd(&netlink.Route{
		LinkIndex: link.Attrs().Index,
		Gw:        net.ParseIP(gw),
		Priority:  metric,
	}))
}
