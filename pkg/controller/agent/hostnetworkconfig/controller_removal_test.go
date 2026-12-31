package hostnetworkconfig

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

const testNode = "node1"

func deletingHNC(statuses map[string]networkv1.HostNetworkConfigNodeStatus) *networkv1.HostNetworkConfig {
	now := metav1.Now()
	return &networkv1.HostNetworkConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "hnc",
			DeletionTimestamp: &now,
			Finalizers:        []string{utils.HostNetworkConfigFinalizer},
		},
		Spec:   networkv1.HostNetworkConfigSpec{ClusterNetwork: "cn1", VlanID: 100},
		Status: networkv1.HostNetworkConfigStatus{NodeStatus: statuses},
	}
}

func readyStatus() networkv1.HostNetworkConfigNodeStatus {
	return networkv1.HostNetworkConfigNodeStatus{
		Mode:       "static",
		Conditions: []networkv1.Condition{{Type: networkv1.Ready, Status: corev1.ConditionTrue, Message: "ok"}},
	}
}

func newRemovalHandler(cs *fake.Clientset, cleanup func(*networkv1.HostNetworkConfig) error) *Handler {
	return &Handler{
		nodeName:           testNode,
		hostNetworkClient:  fakeclients.HostNetworkConfigClient(cs.NetworkV1beta1().HostNetworkConfigs),
		cleanupInterfaceFn: cleanup,
	}
}

func nodeStatusOf(t *testing.T, cs *fake.Clientset, node string) networkv1.HostNetworkConfigNodeStatus {
	hnc, err := cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), "hnc", metav1.GetOptions{})
	require.NoError(t, err)
	return hnc.Status.NodeStatus[node]
}

func conditionOf(ns networkv1.HostNetworkConfigNodeStatus, t string) *networkv1.Condition {
	for i := range ns.Conditions {
		if string(ns.Conditions[i].Type) == t {
			return &ns.Conditions[i]
		}
	}
	return nil
}

func TestOnChangeNilObject(t *testing.T) {
	got, err := newRemovalHandler(fake.NewSimpleClientset(), nil).OnChange("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestOnDeletingCleansUpAndReports(t *testing.T) {
	hnc := deletingHNC(map[string]networkv1.HostNetworkConfigNodeStatus{
		testNode: readyStatus(),
		"other":  readyStatus(),
	})
	cs := fake.NewSimpleClientset(hnc)

	calls := 0
	h := newRemovalHandler(cs, func(got *networkv1.HostNetworkConfig) error {
		calls++
		assert.Equal(t, "hnc", got.Name)
		return nil
	})

	// OnChange dispatches a deleting object to the clean up
	got, err := h.OnChange("", hnc)
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Equal(t, 1, calls)

	ns := nodeStatusOf(t, cs, testNode)
	cleaned := conditionOf(ns, string(networkv1.CleanedUp))
	require.NotNil(t, cleaned)
	assert.Equal(t, corev1.ConditionTrue, cleaned.Status)
	assert.True(t, utils.IsHostNetworkConfigNodeCleanedUp(ns))
	require.NotNil(t, conditionOf(ns, string(networkv1.Ready)), "the existing conditions are kept")
	assert.Equal(t, "static", ns.Mode, "the other fields of the node status are kept")

	assert.False(t, utils.IsHostNetworkConfigNodeCleanedUp(nodeStatusOf(t, cs, "other")), "other nodes are not touched")
}

func TestOnDeletingFailureIsReportedAndRetried(t *testing.T) {
	hnc := deletingHNC(map[string]networkv1.HostNetworkConfigNodeStatus{testNode: readyStatus()})
	cs := fake.NewSimpleClientset(hnc)
	h := newRemovalHandler(cs, func(*networkv1.HostNetworkConfig) error { return errors.New("netlink busy") })

	got, err := h.OnChange("", hnc)
	assert.ErrorContains(t, err, "netlink busy")
	assert.Nil(t, got)

	ns := nodeStatusOf(t, cs, testNode)
	assert.False(t, utils.IsHostNetworkConfigNodeCleanedUp(ns))
	failed := conditionOf(ns, string(networkv1.CleanedUp))
	require.NotNil(t, failed)
	assert.Equal(t, corev1.ConditionFalse, failed.Status)
	assert.Equal(t, "CleanupFailed", failed.Reason)
	assert.Contains(t, failed.Message, "netlink busy")

	// the retry succeeds and replaces the failure
	h.cleanupInterfaceFn = func(*networkv1.HostNetworkConfig) error { return nil }
	retry, err := cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), "hnc", metav1.GetOptions{})
	require.NoError(t, err)
	_, err = h.OnChange("", retry)
	require.NoError(t, err)

	ns = nodeStatusOf(t, cs, testNode)
	assert.True(t, utils.IsHostNetworkConfigNodeCleanedUp(ns))
	count := 0
	for _, c := range ns.Conditions {
		if c.Type == networkv1.CleanedUp {
			count++
		}
	}
	assert.Equal(t, 1, count, "the CleanedUp condition is replaced, not duplicated")
}

func TestOnDeletingSkips(t *testing.T) {
	cleanedStatus := readyStatus()
	cleanedStatus.Conditions = utils.SetHostNetworkConfigNodeCleanedUp(cleanedStatus.Conditions, true, "CleanedUp", "")

	tests := []struct {
		name     string
		statuses map[string]networkv1.HostNetworkConfigNodeStatus
	}{
		{"this node never reported on the object", map[string]networkv1.HostNetworkConfigNodeStatus{"other": readyStatus()}},
		{"no node status at all", nil},
		{"this node is already cleaned up", map[string]networkv1.HostNetworkConfigNodeStatus{testNode: cleanedStatus}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			hnc := deletingHNC(tc.statuses)
			cs := fake.NewSimpleClientset(hnc)
			h := newRemovalHandler(cs, func(*networkv1.HostNetworkConfig) error {
				t.Fatal("clean up must not run")
				return nil
			})

			got, err := h.OnChange("", hnc)
			require.NoError(t, err)
			assert.Equal(t, hnc, got)
		})
	}
}
