package hostnetworkconfig

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

func TestCheckIsolatedClusterNetwork(t *testing.T) {
	const (
		meshCN   = "mesh"
		bridgeCN = "data"
	)

	nchclientset := fake.NewSimpleClientset()
	vcClient := fakeclients.VlanConfigClient(nchclientset.NetworkV1beta1().VlanConfigs)
	for _, vc := range []*networkv1.VlanConfig{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "mesh-vc", Labels: map[string]string{utils.KeyClusterNetworkLabel: meshCN}},
			Spec: networkv1.VlanConfigSpec{
				ClusterNetwork: meshCN,
				Uplink:         networkv1.Uplink{Mode: networkv1.UplinkModeIsolated, NICs: []string{"eth1", "eth2"}},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "data-vc", Labels: map[string]string{utils.KeyClusterNetworkLabel: bridgeCN}},
			Spec: networkv1.VlanConfigSpec{
				ClusterNetwork: bridgeCN,
				Uplink:         networkv1.Uplink{NICs: []string{"eth3"}},
			},
		},
	} {
		_, err := vcClient.Create(vc)
		assert.NoError(t, err)
	}
	vcCache := fakeclients.VlanConfigCache(nchclientset.NetworkV1beta1().VlanConfigs)

	tests := []struct {
		name    string
		cn      string
		managed bool
		wantErr bool
	}{
		{name: "user host network on an isolated cluster network is rejected", cn: meshCN, wantErr: true},
		{name: "RWX-managed host network on an isolated cluster network is allowed", cn: meshCN, managed: true},
		{name: "user host network on a bridged cluster network is allowed", cn: bridgeCN},
		{name: "RWX-managed host network on a bridged cluster network is allowed", cn: bridgeCN, managed: true},
		{name: "host network on the management cluster network is allowed", cn: utils.ManagementClusterNetworkName},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hnc := newRWXTestHNC(tc.managed, func(h *networkv1.HostNetworkConfig) { h.Spec.ClusterNetwork = tc.cn })
			err := checkIsolatedClusterNetwork(hnc, vcCache)
			if tc.wantErr {
				assert.ErrorContains(t, err, "isolated uplinks")
			} else {
				assert.NoError(t, err)
			}
		})
	}
}
