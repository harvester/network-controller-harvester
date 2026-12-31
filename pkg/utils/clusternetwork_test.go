package utils

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestIsClusterNetworkNameValid(t *testing.T) {
	ok, err := IsClusterNetworkNameValid(strings.Repeat("a", MaxClusterNetworkNameLen))
	assert.True(t, ok)
	assert.NoError(t, err)

	ok, err = IsClusterNetworkNameValid(strings.Repeat("a", MaxClusterNetworkNameLen+1))
	assert.False(t, ok)
	assert.Error(t, err)

	ok, err = IsClusterNetworkNameValid("")
	assert.True(t, ok)
	assert.NoError(t, err)
}

func TestClusterNetworkVlanAnnotations(t *testing.T) {
	// nil safety
	assert.False(t, AreClusterNetworkVlanAnnotationsUnchanged(nil, "1", "h"))
	assert.NotPanics(t, func() { SetClusterNetworkVlanAnnotations(nil, "1", "h") })

	cn := &networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: "cn"}}
	assert.False(t, AreClusterNetworkVlanAnnotationsUnchanged(cn, "1,2", "h1"))

	SetClusterNetworkVlanAnnotations(cn, "1,2", "h1")
	assert.Equal(t, "1,2", cn.Annotations[KeyVlanIDSetStr])
	assert.Equal(t, "h1", cn.Annotations[KeyVlanIDSetStrHash])
	assert.True(t, AreClusterNetworkVlanAnnotationsUnchanged(cn, "1,2", "h1"))
	assert.False(t, AreClusterNetworkVlanAnnotationsUnchanged(cn, "1,2,3", "h1"))
	assert.False(t, AreClusterNetworkVlanAnnotationsUnchanged(cn, "1,2", "h2"))

	// existing annotations are preserved
	cn.Annotations["other"] = "x"
	SetClusterNetworkVlanAnnotations(cn, "5", "h5")
	assert.Equal(t, "x", cn.Annotations["other"])
	assert.True(t, AreClusterNetworkVlanAnnotationsUnchanged(cn, "5", "h5"))
}

func TestGetClusterNetworkName(t *testing.T) {
	name, err := GetClusterNetworkName("mgmt" + BridgeSuffix)
	assert.NoError(t, err)
	assert.Equal(t, "mgmt", name)

	name, err = GetClusterNetworkName("cn1" + BridgeSuffix + ".100")
	assert.NoError(t, err)
	assert.Equal(t, "cn1", name)

	_, err = GetClusterNetworkName("eth0")
	assert.Error(t, err)
}
