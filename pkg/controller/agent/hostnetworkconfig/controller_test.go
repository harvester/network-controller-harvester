package hostnetworkconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestIPFamilyHasIPv6(t *testing.T) {
	assert.False(t, ipFamilyHasIPv6(""), "an empty family means IPv4 only")
	assert.False(t, ipFamilyHasIPv6(networkv1.IPFamilyIPv4))
	assert.True(t, ipFamilyHasIPv6(networkv1.IPFamilyIPv6))
	assert.True(t, ipFamilyHasIPv6(networkv1.IPFamilyDualIPv4First))
}
