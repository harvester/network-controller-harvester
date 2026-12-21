package hostnetworkconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

func mgmtCN(mgmtIntf string) *networkv1.ClusterNetwork {
	cn := &networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: utils.ManagementClusterNetworkName}}
	if mgmtIntf != "" {
		cn.Annotations = map[string]string{utils.KeyMgmtInterface: mgmtIntf}
	}
	return cn
}

func TestCheckMgmtVlan(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cn      *networkv1.ClusterNetwork
		vid     uint16
		wantErr bool
	}{
		{name: "untagged mgmt rejects vlan 1", cn: mgmtCN("mgmt-br"), vid: 1, wantErr: true},
		{name: "untagged mgmt rejects untagged vlan 0", cn: mgmtCN("mgmt-br"), vid: 0, wantErr: true},
		{name: "untagged mgmt allows vlan 100", cn: mgmtCN("mgmt-br"), vid: 100},
		{name: "mgmt vlan 100 allows untagged vlan 0", cn: mgmtCN("mgmt-br.100"), vid: 0},
		{name: "mgmt vlan 1 rejects vlan 1", cn: mgmtCN("mgmt-br.1"), vid: 1, wantErr: true},
		{name: "mgmt vlan 100 rejects vlan 100", cn: mgmtCN("mgmt-br.100"), vid: 100, wantErr: true},
		{name: "mgmt vlan 100 allows native vlan 1", cn: mgmtCN("mgmt-br.100"), vid: 1},
		{name: "mgmt vlan 100 allows vlan 200", cn: mgmtCN("mgmt-br.100"), vid: 200},
		{name: "no annotation allows, the agent checks", cn: mgmtCN(""), vid: 1},
		{name: "malformed annotation is ignored", cn: mgmtCN("eth0"), vid: 1},
		{name: "other cluster networks are not checked", cn: &networkv1.ClusterNetwork{
			ObjectMeta: metav1.ObjectMeta{Name: "cn1", Annotations: map[string]string{utils.KeyMgmtInterface: "mgmt-br"}},
		}, vid: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hnc := &networkv1.HostNetworkConfig{Spec: networkv1.HostNetworkConfigSpec{ClusterNetwork: tc.cn.Name, VlanID: tc.vid}}
			err := checkMgmtVlan(tc.cn, hnc)
			if tc.wantErr {
				assert.ErrorContains(t, err, "is the management network")
				return
			}
			assert.NoError(t, err)
		})
	}
}

func TestCreateHostNetworkConfigOnMgmtVlan(t *testing.T) {
	clientset := fake.NewSimpleClientset()
	_, err := fakeclients.ClusterNetworkClient(clientset.NetworkV1beta1().ClusterNetworks).Create(mgmtCN("mgmt-br.100"))
	require.NoError(t, err)

	validator := NewHostNetworkConfigValidator(
		fakeclients.NetworkAttachmentDefinitionCache(clientset.K8sCniCncfIoV1().NetworkAttachmentDefinitions),
		fakeclients.ClusterNetworkCache(clientset.NetworkV1beta1().ClusterNetworks),
		fakeclients.HostNetworkConfigCache(clientset.NetworkV1beta1().HostNetworkConfigs),
		fakeclients.VlanConfigCache(clientset.NetworkV1beta1().VlanConfigs),
		fakeclients.VlanStatusCache(clientset.NetworkV1beta1().VlanStatuses),
		fakeclients.NodeCache(clientset.CoreV1().Nodes),
		fakeclients.VirtualMachineCache(clientset.KubevirtV1().VirtualMachines),
	)
	err = validator.Create(nil, &networkv1.HostNetworkConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "storage"},
		Spec: networkv1.HostNetworkConfigSpec{
			ClusterNetwork: utils.ManagementClusterNetworkName, VlanID: 100, Mode: "dhcp",
		},
	})
	assert.ErrorContains(t, err, "vlan 100 is the management network (mgmt-br.100)")
}

// Untagged (0) and native VLAN 1 share the cluster network bridge, so only one HNC
// may use either.
func TestCreateHostNetworkConfigUntaggedAndVlan1Conflict(t *testing.T) {
	for _, tc := range []struct {
		existing, created uint16
		wantErr           bool
	}{
		{existing: 1, created: 0, wantErr: true},
		{existing: 0, created: 1, wantErr: true},
		{existing: 0, created: 0, wantErr: true},
		{existing: 0, created: 100},
	} {
		clientset := fake.NewSimpleClientset()
		_, err := fakeclients.ClusterNetworkClient(clientset.NetworkV1beta1().ClusterNetworks).Create(
			&networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: "cn1"}})
		require.NoError(t, err)
		_, err = fakeclients.HostNetworkConfigClient(clientset.NetworkV1beta1().HostNetworkConfigs).Create(&networkv1.HostNetworkConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "existing"},
			Spec:       networkv1.HostNetworkConfigSpec{ClusterNetwork: "cn1", VlanID: tc.existing, Mode: "dhcp"},
		})
		require.NoError(t, err)

		validator := NewHostNetworkConfigValidator(
			fakeclients.NetworkAttachmentDefinitionCache(clientset.K8sCniCncfIoV1().NetworkAttachmentDefinitions),
			fakeclients.ClusterNetworkCache(clientset.NetworkV1beta1().ClusterNetworks),
			fakeclients.HostNetworkConfigCache(clientset.NetworkV1beta1().HostNetworkConfigs),
			fakeclients.VlanConfigCache(clientset.NetworkV1beta1().VlanConfigs),
			fakeclients.VlanStatusCache(clientset.NetworkV1beta1().VlanStatuses),
			fakeclients.NodeCache(clientset.CoreV1().Nodes),
			fakeclients.VirtualMachineCache(clientset.KubevirtV1().VirtualMachines),
		)
		err = validator.validateHostNetworkConfig(&networkv1.HostNetworkConfig{
			ObjectMeta: metav1.ObjectMeta{Name: "new"},
			Spec:       networkv1.HostNetworkConfigSpec{ClusterNetwork: "cn1", VlanID: tc.created, Mode: "dhcp"},
		}, ValidateCreate)
		if tc.wantErr {
			assert.ErrorContains(t, err, "already exists for cluster network cn1", "existing %d, created %d", tc.existing, tc.created)
		} else {
			assert.NoError(t, err, "existing %d, created %d", tc.existing, tc.created)
		}
	}
}
