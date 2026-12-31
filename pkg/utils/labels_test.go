package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io"
	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestGetLabelKeyOfClusterNetwork(t *testing.T) {
	assert.Equal(t, network.GroupName+"/mgmt", GetLabelKeyOfClusterNetwork("mgmt"))
}

func TestHasLabelKey(t *testing.T) {
	assert.True(t, HasLabelKey(map[string]string{"a": "b"}, "a", "b"))
	assert.False(t, HasLabelKey(map[string]string{"a": "c"}, "a", "b"))
	assert.False(t, HasLabelKey(map[string]string{}, "a", "b"))
	assert.False(t, HasLabelKey(nil, "a", "b"))
}

func TestHasSpecificLabelKeys(t *testing.T) {
	funcs := map[string]struct {
		fn  func(map[string]string) bool
		key string
	}{
		"witness": {HasWitnessNodeLabelKey, HarvesterWitnessNodeLabelKey},
		"rwx":     {HasRWXNetworkManagedLabelKey, RWXNetworkManagedLabel},
		"mgmt":    {HasMgmtClusterNetworkLabelKey, HarvesterMgmtClusterNetworkLabeyKey},
	}
	for name, f := range funcs {
		t.Run(name, func(t *testing.T) {
			assert.True(t, f.fn(map[string]string{f.key: ValueTrue}))
			assert.False(t, f.fn(map[string]string{f.key: ValueFalse}))
			assert.False(t, f.fn(map[string]string{"other": ValueTrue}))
			assert.False(t, f.fn(nil))
		})
	}
}

func TestSetMgmtClusterNetworkLabelKey(t *testing.T) {
	// nil map must not panic
	assert.NotPanics(t, func() { SetMgmtClusterNetworkLabelKey(nil) })

	lbs := map[string]string{"keep": "me"}
	SetMgmtClusterNetworkLabelKey(lbs)
	assert.True(t, HasMgmtClusterNetworkLabelKey(lbs))
	assert.Equal(t, "me", lbs["keep"])
}

func TestIsClusterNetworkLabelValid(t *testing.T) {
	tests := []struct {
		name      string
		labels    map[string]string
		cn        string
		valid     bool
		wantLabel string
	}{
		{"nil labels", nil, "cn1", false, ""},
		{"empty label", map[string]string{KeyClusterNetworkLabel: ""}, "cn1", false, ""},
		{"mismatch", map[string]string{KeyClusterNetworkLabel: "cn2"}, "cn1", false, "cn2"},
		{"match", map[string]string{KeyClusterNetworkLabel: "cn1"}, "cn1", true, ""},
		{"both empty", map[string]string{}, "", false, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vc := &networkv1.VlanConfig{
				ObjectMeta: metav1.ObjectMeta{Labels: tc.labels},
				Spec:       networkv1.VlanConfigSpec{ClusterNetwork: tc.cn},
			}
			ok, lb := IsClusterNetworkLabelValid(vc)
			assert.Equal(t, tc.valid, ok)
			assert.Equal(t, tc.wantLabel, lb)
		})
	}
}
