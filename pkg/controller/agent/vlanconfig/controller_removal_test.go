package vlanconfig

import (
	"context"
	"testing"

	ctlcorev1 "github.com/rancher/wrangler/v3/pkg/generated/controllers/core/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

const (
	rmTestNode = "node1"
	// a cluster network which does not exist on the machine running the tests, so the teardown finds
	// no link and treats the vlan as torn down
	rmTestCN = "tstcn1"
)

// rmNodeClient implements only the Update used by the handler on top of the fake clientset
type rmNodeClient struct {
	ctlcorev1.NodeClient
	cs *fake.Clientset
}

func (c rmNodeClient) Update(n *corev1.Node) (*corev1.Node, error) {
	return c.cs.CoreV1().Nodes().Update(context.TODO(), n, metav1.UpdateOptions{})
}

// rmVSClient implements only the Delete used by the handler on top of the fake clientset
type rmVSClient struct {
	ctlnetworkv1.VlanStatusClient
	cs *fake.Clientset
}

func (c rmVSClient) Delete(name string, opts *metav1.DeleteOptions) error {
	return c.cs.NetworkV1beta1().VlanStatuses().Delete(context.TODO(), name, *opts)
}

type rmHNCController struct {
	ctlnetworkv1.HostNetworkConfigController
}

func (rmHNCController) Enqueue(string) {}

func newRemovalHandler(cs *fake.Clientset) Handler {
	return Handler{
		nodeName:                    rmTestNode,
		nodeClient:                  rmNodeClient{cs: cs},
		nodeCache:                   fakeclients.NodeCache(cs.CoreV1().Nodes),
		vsClient:                    rmVSClient{cs: cs},
		vsCache:                     fakeclients.VlanStatusCache(cs.NetworkV1beta1().VlanStatuses),
		hostNetworkConfigCache:      fakeclients.HostNetworkConfigCache(cs.NetworkV1beta1().HostNetworkConfigs),
		hostNetworkConfigController: rmHNCController{},
	}
}

func rmDeletingVC(cn string) *networkv1.VlanConfig {
	now := metav1.Now()
	return &networkv1.VlanConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "vc1",
			DeletionTimestamp: &now,
			Finalizers:        []string{utils.VlanConfigFinalizer},
		},
		Spec: networkv1.VlanConfigSpec{ClusterNetwork: cn},
	}
}

func rmVlanStatus(name, node string, deleting bool) *networkv1.VlanStatus {
	vs := &networkv1.VlanStatus{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{utils.KeyVlanConfigLabel: "vc1", utils.KeyNodeLabel: node},
		},
		Status: networkv1.VlStatus{ClusterNetwork: rmTestCN, VlanConfig: "vc1", Node: node},
	}
	if deleting {
		now := metav1.Now()
		vs.DeletionTimestamp = &now
		vs.Finalizers = []string{"other"}
	}
	return vs
}

func rmNodeWithLabels() *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: rmTestNode,
		Labels: map[string]string{
			utils.GetLabelKeyOfClusterNetwork(rmTestCN): utils.ValueTrue,
			utils.KeyVlanConfigLabel:                    "vc1",
		},
	}}
}

func TestOnChangeIgnoredVlanConfigs(t *testing.T) {
	h := newRemovalHandler(fake.NewSimpleClientset())

	got, err := h.OnChange("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)

	got, err = h.OnChange("", rmDeletingVC(utils.ManagementClusterNetworkName))
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestOnChangeDeletingTearsDownAndDeletesTheStatus(t *testing.T) {
	cs := fake.NewSimpleClientset(
		rmVlanStatus("vs1", rmTestNode, false),
		rmVlanStatus("vs-other-node", "node2", false),
		rmNodeWithLabels(),
	)
	vc := rmDeletingVC(rmTestCN)

	got, err := newRemovalHandler(cs).OnChange("", vc)
	require.NoError(t, err)
	assert.Equal(t, vc, got)

	// the completion record of this node is gone, the one of another node is untouched
	_, err = cs.NetworkV1beta1().VlanStatuses().Get(context.TODO(), "vs1", metav1.GetOptions{})
	assert.True(t, apierrors.IsNotFound(err))
	_, err = cs.NetworkV1beta1().VlanStatuses().Get(context.TODO(), "vs-other-node", metav1.GetOptions{})
	assert.NoError(t, err)

	// the node labels of the vlanconfig are removed
	node, err := cs.CoreV1().Nodes().Get(context.TODO(), rmTestNode, metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotContains(t, node.Labels, utils.KeyVlanConfigLabel)
	assert.NotContains(t, node.Labels, utils.GetLabelKeyOfClusterNetwork(rmTestCN))
}

func TestOnChangeDeletingSkips(t *testing.T) {
	tests := []struct {
		name string
		objs []runtime.Object
	}{
		{"this node has no vlanstatus, nothing to tear down", []runtime.Object{rmVlanStatus("vs-other-node", "node2", false)}},
		{"no vlanstatus at all", nil},
		{"the vlanstatus is already being deleted, the teardown is done", []runtime.Object{rmVlanStatus("vs1", rmTestNode, true), rmNodeWithLabels()}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(tc.objs...)
			vc := rmDeletingVC(rmTestCN)

			got, err := newRemovalHandler(cs).OnChange("", vc)
			require.NoError(t, err)
			assert.Equal(t, vc, got)

			// nothing was changed: the labels of the node are still there
			if len(tc.objs) > 1 {
				node, err := cs.CoreV1().Nodes().Get(context.TODO(), rmTestNode, metav1.GetOptions{})
				require.NoError(t, err)
				assert.Contains(t, node.Labels, utils.KeyVlanConfigLabel)
			}
		})
	}
}

func TestOnChangeDeletingInvalidVlanStatusList(t *testing.T) {
	cs := fake.NewSimpleClientset(rmVlanStatus("vs1", rmTestNode, false), rmVlanStatus("vs2", rmTestNode, false))

	got, err := newRemovalHandler(cs).OnChange("", rmDeletingVC(rmTestCN))
	assert.ErrorContains(t, err, "invalid vlanstatus list")
	assert.Nil(t, got)
}
