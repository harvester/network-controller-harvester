package iface

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"
)

func TestCheckHostInterface(t *testing.T) {
	attrs := netlink.LinkAttrs{Name: "test-br.1", ParentIndex: 10}
	native := &netlink.Macvlan{LinkAttrs: attrs, Mode: netlink.MACVLAN_MODE_BRIDGE}
	tagged := &netlink.Vlan{LinkAttrs: attrs, VlanId: 1}
	for _, tc := range []struct {
		name   string
		link   netlink.Link
		wanted netlink.Link
		valid  bool
	}{
		{name: "reuse native interface", link: native, wanted: native, valid: true},
		{name: "reuse tagged interface", link: tagged, wanted: tagged, valid: true},
		{name: "preserve legacy interface", link: tagged, wanted: native},
		{name: "different VLAN", link: &netlink.Vlan{LinkAttrs: attrs, VlanId: 2011}, wanted: tagged},
		{name: "different macvlan mode", link: &netlink.Macvlan{
			LinkAttrs: attrs, Mode: netlink.MACVLAN_MODE_PRIVATE,
		}, wanted: native},
		{name: "different parent", link: &netlink.Macvlan{
			LinkAttrs: netlink.LinkAttrs{Name: attrs.Name, ParentIndex: 20},
			Mode:      netlink.MACVLAN_MODE_BRIDGE,
		}, wanted: native},
		{name: "unrelated interface", link: &netlink.Dummy{LinkAttrs: attrs}, wanted: native},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkHostInterface(tc.link, tc.wanted)
			if tc.valid {
				assert.NoError(t, err)
				return
			}
			assert.Error(t, err)
		})
	}
}
