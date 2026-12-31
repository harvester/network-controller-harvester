package clusternetwork

import (
	"context"
	"errors"
	"testing"

	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	ctlcniv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/k8s.cni.cncf.io/v1"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

// The generated controller clients are large interfaces. These adapters implement only the
// methods used by the handler on top of the fake clientset, and panic (nil embedded interface)
// if the handler calls anything else.

type lmClientAdapter struct {
	ctlnetworkv1.LinkMonitorClient
	cs        *fake.Clientset
	createErr error
}

func (a lmClientAdapter) Create(lm *networkv1.LinkMonitor) (*networkv1.LinkMonitor, error) {
	if a.createErr != nil {
		return nil, a.createErr
	}
	return a.cs.NetworkV1beta1().LinkMonitors().Create(context.TODO(), lm, metav1.CreateOptions{})
}

func (a lmClientAdapter) Delete(name string, opts *metav1.DeleteOptions) error {
	return a.cs.NetworkV1beta1().LinkMonitors().Delete(context.TODO(), name, *opts)
}

type lmCacheAdapter struct {
	ctlnetworkv1.LinkMonitorCache
	cs     *fake.Clientset
	getErr error
}

func (a lmCacheAdapter) Get(name string) (*networkv1.LinkMonitor, error) {
	if a.getErr != nil {
		return nil, a.getErr
	}
	return a.cs.NetworkV1beta1().LinkMonitors().Get(context.TODO(), name, metav1.GetOptions{})
}

type nadClientAdapter struct {
	ctlcniv1.NetworkAttachmentDefinitionClient
	cs        *fake.Clientset
	updateErr error
	updates   *int
}

func (a nadClientAdapter) Update(nad *nadv1.NetworkAttachmentDefinition) (*nadv1.NetworkAttachmentDefinition, error) {
	*a.updates++
	if a.updateErr != nil {
		return nil, a.updateErr
	}
	return a.cs.K8sCniCncfIoV1().NetworkAttachmentDefinitions(nad.Namespace).Update(context.TODO(), nad, metav1.UpdateOptions{})
}

func newHandler(cs *fake.Clientset) Handler {
	return Handler{
		lmClient:          lmClientAdapter{cs: cs},
		lmCache:           lmCacheAdapter{cs: cs},
		cnClient:          fakeclients.ClusterNetworkClient(cs.NetworkV1beta1().ClusterNetworks),
		nadCache:          fakeclients.NetworkAttachmentDefinitionCache(cs.K8sCniCncfIoV1().NetworkAttachmentDefinitions),
		hostNetworkCache:  fakeclients.HostNetworkConfigCache(cs.NetworkV1beta1().HostNetworkConfigs),
		hostNetworkClient: fakeclients.HostNetworkConfigClient(cs.NetworkV1beta1().HostNetworkConfigs),
		nodeCache:         fakeclients.NodeCache(cs.CoreV1().Nodes),
	}
}

func newCN(name string, ready bool) *networkv1.ClusterNetwork {
	cn := &networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: name}}
	if ready {
		networkv1.Ready.True(&cn.Status)
	} else {
		networkv1.Ready.False(&cn.Status)
	}
	return cn
}

func TestEnsureLinkMonitor(t *testing.T) {
	now := metav1.Now()
	deleting := newCN("cn1", true)
	deleting.DeletionTimestamp = &now

	tests := []struct {
		name       string
		cn         *networkv1.ClusterNetwork
		existing   *networkv1.LinkMonitor
		createErr  error
		getErr     error
		expectErr  bool
		expectNil  bool // handler returns nil object
		expectLM   bool
		expectRule string
	}{
		{name: "nil cluster network", cn: nil, expectNil: true},
		{name: "deleting cluster network is ignored", cn: deleting, expectNil: true},
		{name: "unready cluster network creates nothing", cn: newCN("cn1", false)},
		{name: "ready cluster network creates link monitor", cn: newCN("cn1", true), expectLM: true, expectRule: "cn1(-br|-bo)"},
		{
			name:     "existing link monitor is kept",
			cn:       newCN("cn1", true),
			existing: &networkv1.LinkMonitor{ObjectMeta: metav1.ObjectMeta{Name: "cn1"}},
			expectLM: true,
		},
		{name: "cache error is returned", cn: newCN("cn1", true), getErr: errors.New("boom"), expectErr: true, expectNil: true},
		{name: "create error is returned", cn: newCN("cn1", true), createErr: errors.New("boom"), expectErr: true, expectNil: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset()
			if tc.existing != nil {
				_, err := cs.NetworkV1beta1().LinkMonitors().Create(context.TODO(), tc.existing, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			h := newHandler(cs)
			h.lmClient = lmClientAdapter{cs: cs, createErr: tc.createErr}
			h.lmCache = lmCacheAdapter{cs: cs, getErr: tc.getErr}

			got, err := h.EnsureLinkMonitor("", tc.cn)
			assert.Equal(t, tc.expectErr, err != nil)
			assert.Equal(t, tc.expectNil, got == nil)

			if tc.cn == nil {
				return
			}
			lm, err := cs.NetworkV1beta1().LinkMonitors().Get(context.TODO(), tc.cn.Name, metav1.GetOptions{})
			if !tc.expectLM {
				assert.True(t, apierrors.IsNotFound(err))
				return
			}
			require.NoError(t, err)
			if tc.expectRule != "" {
				assert.Equal(t, tc.expectRule, lm.Spec.TargetLinkRule.NameRule)
			}
		})
	}
}

func TestDeleteLinkMonitor(t *testing.T) {
	lm := &networkv1.LinkMonitor{ObjectMeta: metav1.ObjectMeta{Name: "cn1"}}

	t.Run("nil cluster network", func(t *testing.T) {
		got, err := newHandler(fake.NewSimpleClientset()).DeleteLinkMonitor("", nil)
		assert.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("missing link monitor is not an error", func(t *testing.T) {
		got, err := newHandler(fake.NewSimpleClientset()).DeleteLinkMonitor("", newCN("cn1", true))
		assert.NoError(t, err)
		assert.NotNil(t, got)
	})

	t.Run("existing link monitor is deleted", func(t *testing.T) {
		cs := fake.NewSimpleClientset(lm)
		_, err := newHandler(cs).DeleteLinkMonitor("", newCN("cn1", true))
		assert.NoError(t, err)
		_, err = cs.NetworkV1beta1().LinkMonitors().Get(context.TODO(), "cn1", metav1.GetOptions{})
		assert.True(t, apierrors.IsNotFound(err))
	})

	t.Run("cache error is returned", func(t *testing.T) {
		cs := fake.NewSimpleClientset(lm)
		h := newHandler(cs)
		h.lmCache = lmCacheAdapter{cs: cs, getErr: errors.New("boom")}
		got, err := h.DeleteLinkMonitor("", newCN("cn1", true))
		assert.Error(t, err)
		assert.Nil(t, got)
	})
}

func newNad(name, cn string, lbs map[string]string) *nadv1.NetworkAttachmentDefinition {
	all := map[string]string{utils.KeyClusterNetworkLabel: cn}
	for k, v := range lbs {
		all[k] = v
	}
	return &nadv1.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: "default", Name: name, Labels: all}}
}

func TestSetNadReadyLabel(t *testing.T) {
	now := metav1.Now()
	deletingCN := newCN("cn1", true)
	deletingCN.DeletionTimestamp = &now
	deletingNad := newNad("deleting", "cn1", nil)
	deletingNad.DeletionTimestamp = &now

	readyLabel := func(v string) map[string]string { return map[string]string{utils.KeyNetworkReady: v} }

	tests := []struct {
		name        string
		cn          *networkv1.ClusterNetwork
		nads        []*nadv1.NetworkAttachmentDefinition
		updateErr   error
		expectLabel map[string]string // nad name -> expected ready label
		expectUpd   int
		expectErr   bool
	}{
		{
			name:        "ready cluster network marks nads ready",
			cn:          newCN("cn1", true),
			nads:        []*nadv1.NetworkAttachmentDefinition{newNad("a", "cn1", nil), newNad("b", "cn1", readyLabel("false"))},
			expectLabel: map[string]string{"a": "true", "b": "true"},
			expectUpd:   2,
		},
		{
			name:        "unready cluster network marks nads unready",
			cn:          newCN("cn1", false),
			nads:        []*nadv1.NetworkAttachmentDefinition{newNad("a", "cn1", readyLabel("true"))},
			expectLabel: map[string]string{"a": "false"},
			expectUpd:   1,
		},
		{
			name:        "deleting cluster network marks nads unready",
			cn:          deletingCN,
			nads:        []*nadv1.NetworkAttachmentDefinition{newNad("a", "cn1", readyLabel("true"))},
			expectLabel: map[string]string{"a": "false"},
			expectUpd:   1,
		},
		{
			name:        "already correct label is not updated",
			cn:          newCN("cn1", true),
			nads:        []*nadv1.NetworkAttachmentDefinition{newNad("a", "cn1", readyLabel("true"))},
			expectLabel: map[string]string{"a": "true"},
		},
		{
			name:        "other cluster networks and deleting nads are untouched",
			cn:          newCN("cn1", true),
			nads:        []*nadv1.NetworkAttachmentDefinition{newNad("other", "cn2", nil), deletingNad},
			expectLabel: map[string]string{"other": "", "deleting": ""},
		},
		{
			name:      "update error is returned",
			cn:        newCN("cn1", true),
			nads:      []*nadv1.NetworkAttachmentDefinition{newNad("a", "cn1", nil)},
			updateErr: errors.New("conflict"),
			expectUpd: 1,
			expectErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset()
			for _, n := range tc.nads {
				_, err := cs.K8sCniCncfIoV1().NetworkAttachmentDefinitions(n.Namespace).Create(context.TODO(), n, metav1.CreateOptions{})
				require.NoError(t, err)
			}
			updates := 0
			h := newHandler(cs)
			h.nadClient = nadClientAdapter{cs: cs, updateErr: tc.updateErr, updates: &updates}

			got, err := h.SetNadReadyLabel("", tc.cn)
			assert.Equal(t, tc.expectErr, err != nil)
			assert.Equal(t, tc.expectUpd, updates)
			if tc.expectErr {
				assert.Nil(t, got)
				return
			}
			assert.NotNil(t, got)
			for name, want := range tc.expectLabel {
				nad, err := cs.K8sCniCncfIoV1().NetworkAttachmentDefinitions("default").Get(context.TODO(), name, metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, want, nad.Labels[utils.KeyNetworkReady], name)
			}
		})
	}

	t.Run("nil cluster network", func(t *testing.T) {
		got, err := newHandler(fake.NewSimpleClientset()).SetNadReadyLabel("", nil)
		assert.NoError(t, err)
		assert.Nil(t, got)
	})
}

func newHNC(name, cn string, ready bool, nodes ...string) *networkv1.HostNetworkConfig {
	hnc := &networkv1.HostNetworkConfig{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec:       networkv1.HostNetworkConfigSpec{ClusterNetwork: cn, VlanID: 100},
	}
	if ready {
		networkv1.Ready.True(&hnc.Status)
	} else {
		networkv1.Ready.False(&hnc.Status)
	}
	if len(nodes) > 0 {
		hnc.Status.NodeStatus = map[string]networkv1.HostNetworkConfigNodeStatus{}
		for _, n := range nodes {
			hnc.Status.NodeStatus[n] = networkv1.HostNetworkConfigNodeStatus{Mode: "static"}
		}
	}
	return hnc
}

func newNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func TestSetHostNetworkStatusReady(t *testing.T) {
	cs := fake.NewSimpleClientset(
		newHNC("unready", "cn1", false),
		newHNC("already-ready", "cn1", true),
		newHNC("other-cn", "cn2", false),
	)
	h := newHandler(cs)

	got, err := h.SetHostNetworkStatus("", newCN("cn1", true))
	require.NoError(t, err)
	assert.NotNil(t, got)

	get := func(name string) *networkv1.HostNetworkConfig {
		hnc, err := cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), name, metav1.GetOptions{})
		require.NoError(t, err)
		return hnc
	}
	assert.True(t, networkv1.Ready.IsTrue(get("unready").Status), "unready one of this cluster network becomes ready")
	assert.True(t, networkv1.Ready.IsTrue(get("already-ready").Status))
	assert.True(t, networkv1.Ready.IsFalse(get("other-cn").Status), "other cluster networks are untouched")
}

func TestSetHostNetworkStatusUnready(t *testing.T) {
	now := metav1.Now()
	deleting := newHNC("deleting", "cn1", true, "node1")
	deleting.DeletionTimestamp = &now

	cs := fake.NewSimpleClientset(
		newHNC("hnc", "cn1", true, "node1", "node2"),
		newHNC("already-unready", "cn1", false, "node1"),
		newHNC("other-cn", "cn2", true, "node1"),
		deleting,
		newNode("node1"),
		newNode("node3"), // not in any NodeStatus
	)
	// node2 exists in the HostNetworkConfig status, but not as a Node, so it is not patched.
	h := newHandler(cs)

	got, err := h.SetHostNetworkStatus("", newCN("cn1", false))
	require.NoError(t, err)
	assert.NotNil(t, got)

	get := func(name string) *networkv1.HostNetworkConfig {
		hnc, err := cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), name, metav1.GetOptions{})
		require.NoError(t, err)
		return hnc
	}

	hnc := get("hnc")
	node1 := hnc.Status.NodeStatus["node1"]
	require.Len(t, node1.Conditions, 1)
	assert.Equal(t, string(networkv1.Ready), string(node1.Conditions[0].Type))
	assert.Equal(t, "False", string(node1.Conditions[0].Status))
	assert.Contains(t, node1.Conditions[0].Message, "cluster network is down")

	assert.Empty(t, hnc.Status.NodeStatus["node2"].Conditions, "a node that no longer exists is not patched")
	assert.NotContains(t, hnc.Status.NodeStatus, "node3", "nodes missing from the status are not added")

	assert.Empty(t, get("already-unready").Status.NodeStatus["node1"].Conditions, "already unready is skipped")
	assert.Empty(t, get("other-cn").Status.NodeStatus["node1"].Conditions, "other cluster networks are untouched")
	assert.Empty(t, get("deleting").Status.NodeStatus["node1"].Conditions, "deleting HostNetworkConfig is skipped")
}

func TestSetHostNetworkStatusDeletingClusterNetworkIsUnready(t *testing.T) {
	now := metav1.Now()
	cn := newCN("cn1", true)
	cn.DeletionTimestamp = &now

	cs := fake.NewSimpleClientset(newHNC("hnc", "cn1", true, "node1"), newNode("node1"))
	_, err := newHandler(cs).SetHostNetworkStatus("", cn)
	require.NoError(t, err)

	hnc, err := cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), "hnc", metav1.GetOptions{})
	require.NoError(t, err)
	assert.NotEmpty(t, hnc.Status.NodeStatus["node1"].Conditions)
}

func TestSetHostNetworkStatusNilClusterNetwork(t *testing.T) {
	got, err := newHandler(fake.NewSimpleClientset()).SetHostNetworkStatus("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestInitializeClusterNetwork(t *testing.T) {
	t.Run("creates a ready mgmt cluster network", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		require.NoError(t, newHandler(cs).initializeClusterNetwork())
		cn, err := cs.NetworkV1beta1().ClusterNetworks().Get(context.TODO(), utils.ManagementClusterNetworkName, metav1.GetOptions{})
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsTrue(cn.Status))
	})

	t.Run("already existing is not an error and not overwritten", func(t *testing.T) {
		existing := newCN(utils.ManagementClusterNetworkName, false)
		cs := fake.NewSimpleClientset(existing)
		require.NoError(t, newHandler(cs).initializeClusterNetwork())
		cn, err := cs.NetworkV1beta1().ClusterNetworks().Get(context.TODO(), utils.ManagementClusterNetworkName, metav1.GetOptions{})
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsFalse(cn.Status))
	})
}

func TestInitializeLinkMonitor(t *testing.T) {
	t.Run("creates the nic link monitor", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		require.NoError(t, newHandler(cs).initializeLinkMonitor())
		lm, err := cs.NetworkV1beta1().LinkMonitors().Get(context.TODO(), nicMonitorName, metav1.GetOptions{})
		require.NoError(t, err)
		assert.NotEmpty(t, lm.Spec.TargetLinkRule.TypeRule)
	})

	t.Run("already existing is not an error", func(t *testing.T) {
		cs := fake.NewSimpleClientset(&networkv1.LinkMonitor{ObjectMeta: metav1.ObjectMeta{Name: nicMonitorName}})
		assert.NoError(t, newHandler(cs).initializeLinkMonitor())
	})

	t.Run("other errors are returned", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		h := newHandler(cs)
		h.lmClient = lmClientAdapter{cs: cs, createErr: errors.New("boom")}
		assert.Error(t, h.initializeLinkMonitor())
	})
}
