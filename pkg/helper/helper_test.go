package helper

import (
	"errors"
	"net"
	"testing"

	"github.com/insomniacslk/dhcp/dhcpv4"
	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	ctlcniv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/k8s.cni.cncf.io/v1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
)

type mockNadClient struct {
	ctlcniv1.NetworkAttachmentDefinitionClient
	nad       *nadv1.NetworkAttachmentDefinition
	getErr    error
	updateErr error
	updated   *nadv1.NetworkAttachmentDefinition
}

func (m *mockNadClient) Get(_, _ string, _ metav1.GetOptions) (*nadv1.NetworkAttachmentDefinition, error) {
	return m.nad, m.getErr
}

func (m *mockNadClient) Update(n *nadv1.NetworkAttachmentDefinition) (*nadv1.NetworkAttachmentDefinition, error) {
	m.updated = n
	return n, m.updateErr
}

func TestNewInform(t *testing.T) {
	ciaddr := net.ParseIP("192.168.1.10")
	hwaddr, err := net.ParseMAC("00:11:22:33:44:55")
	assert.NoError(t, err)

	msg, err := newInform(ciaddr, hwaddr)
	assert.NoError(t, err)
	assert.Equal(t, dhcpv4.MessageTypeInform, msg.MessageType())
	assert.True(t, msg.ClientIPAddr.Equal(ciaddr))
	assert.Equal(t, hwaddr, msg.ClientHWAddr)

	requested := msg.ParameterRequestList()
	for _, opt := range []dhcpv4.OptionCode{
		dhcpv4.OptionSubnetMask,
		dhcpv4.OptionRouter,
		dhcpv4.OptionDomainName,
		dhcpv4.OptionDomainNameServer,
	} {
		assert.True(t, requested.Has(opt), "option %v should be requested", opt)
	}
}

func TestRecordToNad(t *testing.T) {
	sel := &nadv1.NetworkSelectionElement{Namespace: "default", Name: "nad1"}
	conf := &utils.Layer3NetworkConf{Mode: utils.Auto, CIDR: "10.0.0.0/24", Gateway: "10.0.0.1"}
	expected, err := conf.ToString()
	assert.NoError(t, err)

	tests := []struct {
		name      string
		client    *mockNadClient
		expectErr bool
		expectUpd bool
	}{
		{
			name: "nil annotations are initialized",
			client: &mockNadClient{nad: &nadv1.NetworkAttachmentDefinition{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "nad1"}}},
			expectUpd: true,
		},
		{
			name: "existing annotations are preserved",
			client: &mockNadClient{nad: &nadv1.NetworkAttachmentDefinition{
				ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: "nad1",
					Annotations: map[string]string{"foo": "bar"}}}},
			expectUpd: true,
		},
		{
			name:      "get error is returned",
			client:    &mockNadClient{getErr: errors.New("not found")},
			expectErr: true,
		},
		{
			name: "update error is returned",
			client: &mockNadClient{
				nad:       &nadv1.NetworkAttachmentDefinition{},
				updateErr: errors.New("conflict"),
			},
			expectErr: true,
			expectUpd: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := &NetHelper{nadClient: tc.client}
			err := h.RecordToNad(sel, conf)
			assert.Equal(t, tc.expectErr, err != nil)
			if !tc.expectUpd {
				assert.Nil(t, tc.client.updated)
				return
			}
			assert.NotNil(t, tc.client.updated)
			assert.Equal(t, expected, tc.client.updated.Annotations[utils.KeyNetworkRoute])
			if tc.client.nad.Annotations != nil {
				// the cached object must not be mutated
				assert.NotContains(t, tc.client.nad.Annotations, utils.KeyNetworkRoute)
				assert.Equal(t, "bar", tc.client.updated.Annotations["foo"])
			}
		})
	}
}
