package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestCompareStringSlices(t *testing.T) {
	tests := []struct {
		name string
		a, b []string
		want bool
	}{
		{"both nil", nil, nil, true},
		{"nil and empty", nil, []string{}, true},
		{"same order", []string{"a", "b"}, []string{"a", "b"}, true},
		{"different order", []string{"a", "b"}, []string{"b", "a"}, true},
		{"different length", []string{"a"}, []string{"a", "b"}, false},
		{"different content", []string{"a", "b"}, []string{"a", "c"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, compareStringSlices(tc.a, tc.b))
		})
	}
}

func TestBuildUpdatedVlanConfig(t *testing.T) {
	info := &MgmtBondInterfaceInfo{MTU: 1500, BondMode: "active-backup", SlaveNames: []string{"eth0", "eth1"}}

	t.Run("nil vlanconfig", func(t *testing.T) {
		assert.False(t, BuildUpdatedVlanConfig(nil, info))
	})

	t.Run("empty uplink is filled with defaults and reported changed", func(t *testing.T) {
		vc := &networkv1.VlanConfig{}
		assert.True(t, BuildUpdatedVlanConfig(vc, info))
		assert.Equal(t, 1500, vc.Spec.Uplink.LinkAttrs.MTU)
		assert.Equal(t, -1, vc.Spec.Uplink.LinkAttrs.TxQLen)
		assert.Equal(t, -1, vc.Spec.Uplink.BondOptions.Miimon)
		assert.Equal(t, networkv1.BondMoDeActiveBackup, vc.Spec.Uplink.BondOptions.Mode)
		assert.Equal(t, []string{"eth0", "eth1"}, vc.Spec.Uplink.NICs)
	})

	t.Run("already in sync is idempotent", func(t *testing.T) {
		vc := &networkv1.VlanConfig{}
		BuildUpdatedVlanConfig(vc, info)
		assert.False(t, BuildUpdatedVlanConfig(vc, info))
	})

	t.Run("each field change is detected", func(t *testing.T) {
		for name, mutate := range map[string]func(*MgmtBondInterfaceInfo){
			"mtu":  func(i *MgmtBondInterfaceInfo) { i.MTU = 9000 },
			"mode": func(i *MgmtBondInterfaceInfo) { i.BondMode = "802.3ad" },
			"nics": func(i *MgmtBondInterfaceInfo) { i.SlaveNames = []string{"eth0"} },
		} {
			vc := &networkv1.VlanConfig{}
			BuildUpdatedVlanConfig(vc, info)
			changed := *info
			mutate(&changed)
			assert.True(t, BuildUpdatedVlanConfig(vc, &changed), name)
		}
	})
}
