package vlanconfig

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/record"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

var rmNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

type rmController struct {
	ctlnetworkv1.VlanConfigController
	enqueued []string
	delayed  []time.Duration
}

func (c *rmController) Enqueue(name string) { c.enqueued = append(c.enqueued, name) }

func (c *rmController) EnqueueAfter(_ string, d time.Duration) { c.delayed = append(c.delayed, d) }

type rmEnv struct {
	cs       *fake.Clientset
	handler  Handler
	ctrl     *rmController
	recorder *record.FakeRecorder
}

func newRemovalEnv(objs ...runtime.Object) *rmEnv {
	cs := fake.NewSimpleClientset(objs...)
	ctrl := &rmController{}
	rec := record.NewFakeRecorder(10)
	return &rmEnv{
		cs:       cs,
		ctrl:     ctrl,
		recorder: rec,
		handler: Handler{
			vsCache:      fakeclients.VlanStatusCache(cs.NetworkV1beta1().VlanStatuses),
			vcCache:      fakeclients.VlanConfigCache(cs.NetworkV1beta1().VlanConfigs),
			vcClient:     fakeclients.VlanConfigClient(cs.NetworkV1beta1().VlanConfigs),
			vcController: ctrl,
			nodeCache:    fakeclients.NodeCache(cs.CoreV1().Nodes),
			recorder:     rec,
			now:          func() time.Time { return rmNow },
		},
	}
}

func rmNode(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

func rmVC(cn string, finalizers []string, deletedAgo *time.Duration, annotations map[string]string) *networkv1.VlanConfig {
	vc := &networkv1.VlanConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "vc1", Finalizers: finalizers, Annotations: annotations},
		Spec:       networkv1.VlanConfigSpec{ClusterNetwork: cn},
	}
	if deletedAgo != nil {
		ts := metav1.NewTime(rmNow.Add(-*deletedAgo))
		vc.DeletionTimestamp = &ts
	}
	return vc
}

func rmVS(name, node, vc string, deleting bool, failure string) *networkv1.VlanStatus {
	vs := &networkv1.VlanStatus{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{utils.KeyVlanConfigLabel: vc, utils.KeyNodeLabel: node}},
		Status:     networkv1.VlStatus{Node: node, VlanConfig: vc, ClusterNetwork: "cn1"},
	}
	if failure != "" {
		networkv1.Ready.SetStatusBool(vs, false)
		networkv1.Ready.Message(vs, failure)
	}
	if deleting {
		ts := metav1.NewTime(rmNow)
		vs.DeletionTimestamp = &ts
	}
	return vs
}

func ago(d time.Duration) *time.Duration { return &d }

func vcFinalizers(t *testing.T, e *rmEnv) []string {
	vc, err := e.cs.NetworkV1beta1().VlanConfigs().Get(context.TODO(), "vc1", metav1.GetOptions{})
	require.NoError(t, err)
	return vc.Finalizers
}

func TestCoordinateRemovalNil(t *testing.T) {
	got, err := newRemovalEnv().handler.CoordinateRemoval("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestCoordinateRemovalAddsFinalizer(t *testing.T) {
	t.Run("a vlanconfig gets the finalizer, other finalizers are kept", func(t *testing.T) {
		vc := rmVC("cn1", []string{"other"}, nil, nil)
		e := newRemovalEnv(vc)

		got, err := e.handler.CoordinateRemoval("", vc)
		require.NoError(t, err)
		assert.Equal(t, []string{"other", utils.VlanConfigFinalizer}, got.Finalizers)
		assert.Equal(t, []string{"other", utils.VlanConfigFinalizer}, vcFinalizers(t, e))
	})

	t.Run("it is added only once", func(t *testing.T) {
		vc := rmVC("cn1", []string{utils.VlanConfigFinalizer}, nil, nil)
		e := newRemovalEnv(vc)

		got, err := e.handler.CoordinateRemoval("", vc)
		require.NoError(t, err)
		assert.Equal(t, []string{utils.VlanConfigFinalizer}, got.Finalizers)
	})

	t.Run("the mgmt vlanconfig does not get it", func(t *testing.T) {
		vc := rmVC(utils.ManagementClusterNetworkName, nil, nil, nil)
		e := newRemovalEnv(vc)

		got, err := e.handler.CoordinateRemoval("", vc)
		require.NoError(t, err)
		assert.Empty(t, got.Finalizers)
		assert.Empty(t, vcFinalizers(t, e))
	})
}

func TestCoordinateRemovalDeletingSpecialCases(t *testing.T) {
	t.Run("without our finalizer nothing is done", func(t *testing.T) {
		vc := rmVC("cn1", []string{"other"}, ago(time.Second), nil)
		e := newRemovalEnv(vc, rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1"))

		got, err := e.handler.CoordinateRemoval("", vc)
		require.NoError(t, err)
		assert.Equal(t, vc, got)
		assert.Equal(t, []string{"other"}, vcFinalizers(t, e))
		assert.Empty(t, e.ctrl.delayed)
	})

	t.Run("the mgmt vlanconfig releases an old finalizer at once", func(t *testing.T) {
		vc := rmVC(utils.ManagementClusterNetworkName, []string{utils.VlanConfigFinalizer}, ago(time.Second), nil)
		e := newRemovalEnv(vc, rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1"))

		_, err := e.handler.CoordinateRemoval("", vc)
		require.NoError(t, err)
		assert.Empty(t, vcFinalizers(t, e))
	})
}

func TestCoordinateRemovalDeleting(t *testing.T) {
	tests := []struct {
		name          string
		deletedAgo    time.Duration
		annotations   map[string]string
		objs          []runtime.Object
		wantReleased  bool
		wantDelay     time.Duration
		wantEventPart string
	}{
		{
			name:         "no vlanstatus left, all nodes have torn down",
			deletedAgo:   time.Second,
			objs:         nil,
			wantReleased: true,
		},
		{
			name:       "a vlanstatus of another vlanconfig is not waited for",
			deletedAgo: time.Second,
			objs: []runtime.Object{
				rmVS("other", "n1", "vc2", false, ""), rmNode("n1"),
			},
			wantReleased: true,
		},
		{
			name:       "a vlanstatus which is being deleted means the teardown is done",
			deletedAgo: time.Second,
			objs: []runtime.Object{
				rmVS("vs1", "n1", "vc1", true, ""), rmNode("n1"),
			},
			wantReleased: true,
		},
		{
			name:       "a node which no longer exists is not waited for",
			deletedAgo: time.Second,
			objs: []runtime.Object{
				rmVS("vs1", "gone", "vc1", false, ""),
			},
			wantReleased: true,
		},
		{
			name:       "waits for a node, until the default TTL",
			deletedAgo: time.Minute,
			objs: []runtime.Object{
				rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1"),
				rmVS("vs2", "n2", "vc1", true, ""), rmNode("n2"),
			},
			wantDelay: utils.DefaultRemovalTTL - time.Minute,
		},
		{
			name:        "the TTL of the annotation is used",
			deletedAgo:  time.Minute,
			annotations: map[string]string{utils.KeyRemovalTTL: "1h"},
			objs:        []runtime.Object{rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1")},
			wantDelay:   time.Hour - time.Minute,
		},
		{
			name:       "TTL expired, the finalizer is released and the nodes with their failures are reported",
			deletedAgo: utils.DefaultRemovalTTL + time.Second,
			objs: []runtime.Object{
				rmVS("vs2", "n2", "vc1", false, "tear down VLAN failed: busy"), rmNode("n2"),
				rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1"),
				rmVS("vs3", "n3", "vc1", true, ""), rmNode("n3"),
			},
			wantReleased:  true,
			wantEventPart: "nodes n1, n2 (tear down VLAN failed: busy) did not finish",
		},
		{
			name:          "an invalid TTL annotation falls back to the default",
			deletedAgo:    utils.DefaultRemovalTTL + time.Second,
			annotations:   map[string]string{utils.KeyRemovalTTL: "forever"},
			objs:          []runtime.Object{rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1")},
			wantReleased:  true,
			wantEventPart: "nodes n1 did not finish",
		},
		{
			name:          "a short TTL from the annotation",
			deletedAgo:    time.Minute,
			annotations:   map[string]string{utils.KeyRemovalTTL: "30s"},
			objs:          []runtime.Object{rmVS("vs1", "n1", "vc1", false, ""), rmNode("n1")},
			wantReleased:  true,
			wantEventPart: "nodes n1 did not finish",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			vc := rmVC("cn1", []string{"other", utils.VlanConfigFinalizer}, ago(tc.deletedAgo), tc.annotations)
			e := newRemovalEnv(append([]runtime.Object{vc}, tc.objs...)...)

			got, err := e.handler.CoordinateRemoval("", vc)
			require.NoError(t, err)
			require.NotNil(t, got)

			if tc.wantReleased {
				assert.Equal(t, []string{"other"}, vcFinalizers(t, e), "only our finalizer is released")
				assert.Empty(t, e.ctrl.delayed)
			} else {
				assert.Equal(t, []string{"other", utils.VlanConfigFinalizer}, vcFinalizers(t, e))
				assert.Equal(t, []time.Duration{tc.wantDelay}, e.ctrl.delayed)
			}

			if tc.wantEventPart == "" {
				assert.Empty(t, e.recorder.Events)
				return
			}
			require.Len(t, e.recorder.Events, 1)
			ev := <-e.recorder.Events
			assert.Contains(t, ev, corev1.EventTypeWarning)
			assert.Contains(t, ev, eventReasonRemovalTimeout)
			assert.Contains(t, ev, tc.wantEventPart)
		})
	}
}

func TestEnqueueVlanConfigOfStatus(t *testing.T) {
	e := newRemovalEnv()

	got, err := e.handler.EnqueueVlanConfigOfStatus("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)

	_, err = e.handler.EnqueueVlanConfigOfStatus("", &networkv1.VlanStatus{})
	assert.NoError(t, err)
	assert.Empty(t, e.ctrl.enqueued, "a vlanstatus without a vlanconfig is ignored")

	vs := rmVS("vs1", "n1", "vc1", false, "")
	got, err = e.handler.EnqueueVlanConfigOfStatus("", vs)
	assert.NoError(t, err)
	assert.Same(t, vs, got)
	assert.Equal(t, []string{"vc1"}, e.ctrl.enqueued)
}
