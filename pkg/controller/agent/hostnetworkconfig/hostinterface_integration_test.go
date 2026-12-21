//go:build linux && integration

package hostnetworkconfig

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vishvananda/netlink"
	"github.com/vishvananda/netns"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/network/iface"
)

// Run with scripts/test-host-network (unprivileged, inside a user namespace).
func TestCheckHostInterfaceAllowed(t *testing.T) {
	const node = "node1"
	for _, tc := range []struct {
		name       string
		bridge     string // unique per case: owned addresses are tracked per name
		vid        uint16
		mgmtIntf   func(br string) string
		bridgeAddr []string
		statusIPv4 string // address this node last reported in the HNC status
		legacy     bool   // create an 802.1Q <bridge>.1
		wantErr    string
	}{
		{
			name: "native vlan 1 on a clean bridge", bridge: "a-br", vid: 1,
		},
		{
			name: "native vlan 1 on untagged management bridge", bridge: "b-br", vid: 1,
			mgmtIntf:   func(br string) string { return br },
			bridgeAddr: []string{"10.0.11.1/24"},
			wantErr:    "untagged management network",
		},
		{
			name: "untagged vlan 0 on untagged management bridge", bridge: "h-br", vid: 0,
			mgmtIntf:   func(br string) string { return br },
			bridgeAddr: []string{"10.0.11.1/24"},
			wantErr:    "untagged management network",
		},
		{
			name: "untagged vlan 0 on a clean bridge", bridge: "i-br", vid: 0,
		},
		{
			name: "native vlan 1 on bridge with other host addresses", bridge: "c-br", vid: 1,
			bridgeAddr: []string{"10.0.12.1/24"},
			wantErr:    "would share",
		},
		{
			name: "established HNC tolerates VIPs added by kube-vip", bridge: "d-br", vid: 1,
			bridgeAddr: []string{"192.168.100.240/24", "192.168.100.224/32"},
			statusIPv4: "192.168.100.240/24",
		},
		{
			name: "vlan 1 subinterface is the management interface", bridge: "e-br", vid: 1,
			mgmtIntf: func(br string) string { return br + ".1" },
			legacy:   true,
			wantErr:  "is the management network",
		},
		{
			name: "tagged vlan is the management vlan", bridge: "f-br", vid: 100,
			mgmtIntf: func(br string) string { return br + ".100" },
			wantErr:  "is the management network",
		},
		{
			name: "tagged vlan that is not management", bridge: "g-br", vid: 200,
			mgmtIntf: func(br string) string { return br + ".100" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			original, err := netns.Get()
			require.NoError(t, err)
			defer func() { _ = netns.Set(original); _ = original.Close() }()
			ns, err := netns.New()
			require.NoError(t, err, "run with scripts/test-host-network")
			defer ns.Close()

			filtering := true
			br := &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: tc.bridge}, VlanFiltering: &filtering}
			require.NoError(t, netlink.LinkAdd(br))
			require.NoError(t, netlink.LinkSetUp(br))
			for _, cidr := range tc.bridgeAddr {
				addr, err := netlink.ParseAddr(cidr)
				require.NoError(t, err)
				require.NoError(t, netlink.AddrAdd(br, addr))
			}
			if tc.legacy {
				require.NoError(t, netlink.LinkAdd(&netlink.Vlan{
					LinkAttrs: netlink.LinkAttrs{Name: tc.bridge + ".1", ParentIndex: br.Index}, VlanId: 1,
				}))
			}

			h := &Handler{nodeName: node}
			if tc.mgmtIntf != nil {
				h.mgmtIntfName = tc.mgmtIntf(tc.bridge)
			}
			hnc := &networkv1.HostNetworkConfig{Spec: networkv1.HostNetworkConfigSpec{ClusterNetwork: "test", VlanID: tc.vid}}
			if tc.statusIPv4 != "" {
				hnc.Status.NodeStatus = map[string]networkv1.HostNetworkConfigNodeStatus{
					node: {Network: &networkv1.NodeNetworkState{IPv4: tc.statusIPv4}},
				}
			}

			link, err := netlink.LinkByName(tc.bridge)
			require.NoError(t, err)
			err = h.checkHostInterfaceAllowed(iface.NewLink(link), hnc)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}
