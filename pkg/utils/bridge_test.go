package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

const (
	cn2 = "cn2"
)

func TestBridgeRelatedFunctions(t *testing.T) {
	tests := []struct {
		name      string
		returnErr bool
		errKey    string
	}{
		{
			name:      "Test basic functions of bridge",
			returnErr: false,
			errKey:    "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.True(t, HasMgmtClusterNetworkVlanDevicePrefix("mgmt-br.2025"))
			assert.False(t, HasMgmtClusterNetworkVlanDevicePrefix("mgmt-b0.2025"))
			assert.False(t, HasMgmtClusterNetworkVlanDevicePrefix("ens0.2025"))
			assert.True(t, GetClusterNetworkDevicePrefix(ManagementClusterNetworkName) == "mgmt-br.")

			prefix := GetClusterNetworkDevicePrefix(cn2)
			assert.True(t, prefix == "cn2-br.")
			assert.True(t, HasClusterNetworkDevicePrefix(prefix, cn2))
			assert.True(t, HasClusterNetworkDevicePrefix("cn2-br.2025", prefix))
			assert.False(t, HasClusterNetworkDevicePrefix("cn22-br.", prefix))
			assert.False(t, HasClusterNetworkDevicePrefix("cn22-br.2025", prefix))
			assert.False(t, HasClusterNetworkDevicePrefix("cn22.2025", prefix))
		})
	}
}

func TestGetHostNetworkDevice(t *testing.T) {
	assert.True(t, IsNativeHostNetworkVlan(0))
	assert.True(t, IsNativeHostNetworkVlan(1))
	assert.False(t, IsNativeHostNetworkVlan(2))
	assert.Equal(t, "cn2-br", GetHostNetworkDevice("cn2-br", 0), "untagged uses the bridge")
	assert.Equal(t, "cn2-br", GetHostNetworkDevice("cn2-br", 1), "native VLAN 1 uses the bridge")
	assert.Equal(t, "mgmt-br", GetClusterNetworkHostDevice("mgmt", 0))
	assert.Equal(t, "cn2-br.2025", GetHostNetworkDevice("cn2-br", 2025))
	assert.Equal(t, "mgmt-br", GetClusterNetworkHostDevice("mgmt", 1))
	assert.Equal(t, "mgmt-br.100", GetClusterNetworkHostDevice("mgmt", 100))
}

func TestSameHostNetworkVlan(t *testing.T) {
	assert.True(t, SameHostNetworkVlan(0, 1), "untagged and native VLAN 1 share the bridge")
	assert.True(t, SameHostNetworkVlan(1, 0))
	assert.True(t, SameHostNetworkVlan(0, 0))
	assert.True(t, SameHostNetworkVlan(100, 100))
	assert.False(t, SameHostNetworkVlan(0, 100))
	assert.False(t, SameHostNetworkVlan(1, 2))
}
