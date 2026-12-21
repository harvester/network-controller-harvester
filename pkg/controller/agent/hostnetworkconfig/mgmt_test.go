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

func TestResolveMgmtInterface(t *testing.T) {
	for _, tc := range []struct {
		name      string
		local     string
		annotated string
		want      mgmtDecision
	}{
		{name: "first node publishes", local: "mgmt-br.100", want: mgmtDecision{use: "mgmt-br.100", publish: true}},
		{name: "later node verifies", local: "mgmt-br.100", annotated: "mgmt-br.100", want: mgmtDecision{use: "mgmt-br.100"}},
		{name: "mismatch keeps local, never overwrites", local: "mgmt-br", annotated: "mgmt-br.100",
			want: mgmtDecision{use: "mgmt-br", mismatch: true}},
		{name: "detection failed uses annotation", annotated: "mgmt-br.100", want: mgmtDecision{use: "mgmt-br.100"}},
		{name: "nothing known", want: mgmtDecision{}},
		{name: "malformed annotation is ignored", local: "mgmt-br", annotated: "eth0",
			want: mgmtDecision{use: "mgmt-br", publish: true}},
		{name: "malformed annotation is not used", annotated: "eth0", want: mgmtDecision{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, resolveMgmtInterface(tc.local, tc.annotated))
		})
	}
}

func TestPublishMgmtInterface(t *testing.T) {
	for _, tc := range []struct {
		name    string
		current string
		publish string
		want    string
		wantErr error
	}{
		{name: "empty is written", publish: "mgmt-br.100", want: "mgmt-br.100"},
		{name: "same value is kept", current: "mgmt-br.100", publish: "mgmt-br.100", want: "mgmt-br.100"},
		{name: "different value is never overwritten", current: "mgmt-br.100", publish: "mgmt-br",
			want: "mgmt-br.100", wantErr: errMgmtInterfaceRecorded},
		{name: "malformed value is replaced", current: "eth0", publish: "mgmt-br", want: "mgmt-br"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := fakeclients.ClusterNetworkClient(fake.NewSimpleClientset().NetworkV1beta1().ClusterNetworks)
			cn := &networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: utils.ManagementClusterNetworkName}}
			if tc.current != "" {
				cn.Annotations = map[string]string{utils.KeyMgmtInterface: tc.current}
			}
			_, err := client.Create(cn)
			require.NoError(t, err)

			err = publishMgmtInterface(client, tc.publish)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
			} else {
				assert.NoError(t, err)
			}
			got, err := client.Get(utils.ManagementClusterNetworkName, metav1.GetOptions{})
			require.NoError(t, err)
			assert.Equal(t, tc.want, got.Annotations[utils.KeyMgmtInterface])
		})
	}
}
