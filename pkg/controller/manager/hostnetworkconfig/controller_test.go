package hostnetworkconfig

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

var testNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

type enqueueRecorder struct {
	ctlnetworkv1.HostNetworkConfigController
	calls []time.Duration
}

func (e *enqueueRecorder) EnqueueAfter(_ string, d time.Duration) {
	e.calls = append(e.calls, d)
}

type testEnv struct {
	cs       *fake.Clientset
	handler  *Handler
	enqueue  *enqueueRecorder
	recorder *record.FakeRecorder
}

func newEnv(objs ...runtime.Object) *testEnv {
	cs := fake.NewSimpleClientset(objs...)
	e := &enqueueRecorder{}
	r := record.NewFakeRecorder(10)
	return &testEnv{
		cs:       cs,
		enqueue:  e,
		recorder: r,
		handler: &Handler{
			hncClient:     fakeclients.HostNetworkConfigClient(cs.NetworkV1beta1().HostNetworkConfigs),
			hncController: e,
			nodeCache:     fakeclients.NodeCache(cs.CoreV1().Nodes),
			recorder:      r,
			now:           func() time.Time { return testNow },
		},
	}
}

func node(name string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

// hnc returns a HostNetworkConfig which was requested to be deleted `age` ago.
func deletingHNC(age time.Duration, statuses map[string]bool, annotations map[string]string) *networkv1.HostNetworkConfig {
	ts := metav1.NewTime(testNow.Add(-age))
	h := &networkv1.HostNetworkConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "hnc",
			Finalizers:        []string{utils.HostNetworkConfigFinalizer},
			DeletionTimestamp: &ts,
			Annotations:       annotations,
		},
		Status: networkv1.HostNetworkConfigStatus{NodeStatus: map[string]networkv1.HostNetworkConfigNodeStatus{}},
	}
	for n, cleaned := range statuses {
		ns := networkv1.HostNetworkConfigNodeStatus{
			Conditions: []networkv1.Condition{{Type: networkv1.Ready, Status: corev1.ConditionTrue}},
		}
		if cleaned {
			ns.Conditions = utils.SetHostNetworkConfigNodeCleanedUp(ns.Conditions, true, "CleanedUp", "")
		}
		h.Status.NodeStatus[n] = ns
	}
	return h
}

func finalizersOf(t *testing.T, e *testEnv) []string {
	h, err := e.cs.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), "hnc", metav1.GetOptions{})
	require.NoError(t, err)
	return h.Finalizers
}

func TestOnChangeNil(t *testing.T) {
	got, err := newEnv().handler.OnChange("", nil)
	assert.NoError(t, err)
	assert.Nil(t, got)
}

func TestOnChangeAddsFinalizer(t *testing.T) {
	obj := &networkv1.HostNetworkConfig{ObjectMeta: metav1.ObjectMeta{Name: "hnc", Finalizers: []string{"other"}}}
	e := newEnv(obj)

	got, err := e.handler.OnChange("", obj)
	require.NoError(t, err)
	assert.Equal(t, []string{"other", utils.HostNetworkConfigFinalizer}, got.Finalizers)
	assert.Equal(t, []string{"other", utils.HostNetworkConfigFinalizer}, finalizersOf(t, e))

	// idempotent, nothing is added twice
	got, err = e.handler.OnChange("", got)
	require.NoError(t, err)
	assert.Equal(t, []string{"other", utils.HostNetworkConfigFinalizer}, got.Finalizers)
}

func TestOnChangeDeletingWithoutOurFinalizer(t *testing.T) {
	ts := metav1.NewTime(testNow)
	obj := &networkv1.HostNetworkConfig{ObjectMeta: metav1.ObjectMeta{Name: "hnc", DeletionTimestamp: &ts, Finalizers: []string{"other"}}}
	e := newEnv(obj)

	got, err := e.handler.OnChange("", obj)
	require.NoError(t, err)
	assert.Equal(t, obj, got)
	assert.Equal(t, []string{"other"}, finalizersOf(t, e))
	assert.Empty(t, e.enqueue.calls)
}

func TestOnChangeDeleting(t *testing.T) {
	tests := []struct {
		name          string
		age           time.Duration
		statuses      map[string]bool // node -> cleaned up
		nodes         []string        // nodes which exist
		annotations   map[string]string
		wantReleased  bool
		wantEnqueue   time.Duration // 0: no delayed enqueue
		wantEventPart string
	}{
		{
			name:         "no node status, nothing to wait for",
			age:          time.Second,
			wantReleased: true,
		},
		{
			name:         "all nodes cleaned up",
			age:          time.Second,
			statuses:     map[string]bool{"n1": true, "n2": true},
			nodes:        []string{"n1", "n2"},
			wantReleased: true,
		},
		{
			name:         "a missing node is not waited for",
			age:          time.Second,
			statuses:     map[string]bool{"n1": true, "gone": false},
			nodes:        []string{"n1"},
			wantReleased: true,
		},
		{
			name:        "waits for a node which is not cleaned up, until the default TTL",
			age:         time.Minute,
			statuses:    map[string]bool{"n1": true, "n2": false},
			nodes:       []string{"n1", "n2"},
			wantEnqueue: utils.DefaultHostNetworkConfigRemovalTTL - time.Minute,
		},
		{
			name:        "TTL from the annotation",
			age:         time.Minute,
			statuses:    map[string]bool{"n1": false},
			nodes:       []string{"n1"},
			annotations: map[string]string{utils.KeyHostNetworkConfigRemovalTTL: "1h"},
			wantEnqueue: time.Hour - time.Minute,
		},
		{
			name:          "TTL expired, the finalizer is released and the nodes are reported",
			age:           utils.DefaultHostNetworkConfigRemovalTTL + time.Second,
			statuses:      map[string]bool{"n1": false, "n2": false, "n3": true},
			nodes:         []string{"n1", "n2", "n3"},
			wantReleased:  true,
			wantEventPart: "nodes n1, n2 did not finish",
		},
		{
			name:          "invalid TTL annotation falls back to the default",
			age:           utils.DefaultHostNetworkConfigRemovalTTL + time.Second,
			statuses:      map[string]bool{"n1": false},
			nodes:         []string{"n1"},
			annotations:   map[string]string{utils.KeyHostNetworkConfigRemovalTTL: "forever"},
			wantReleased:  true,
			wantEventPart: "nodes n1 did not finish",
		},
		{
			name:          "short TTL from the annotation",
			age:           time.Minute,
			statuses:      map[string]bool{"n1": false},
			nodes:         []string{"n1"},
			annotations:   map[string]string{utils.KeyHostNetworkConfigRemovalTTL: "30s"},
			wantReleased:  true,
			wantEventPart: "nodes n1 did not finish",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			objs := []runtime.Object{deletingHNC(tc.age, tc.statuses, tc.annotations)}
			for _, n := range tc.nodes {
				objs = append(objs, node(n))
			}
			e := newEnv(objs...)
			hnc := objs[0].(*networkv1.HostNetworkConfig)

			got, err := e.handler.OnChange("", hnc)
			require.NoError(t, err)
			require.NotNil(t, got)

			if tc.wantReleased {
				assert.Empty(t, finalizersOf(t, e))
				assert.Empty(t, e.enqueue.calls)
			} else {
				assert.Equal(t, []string{utils.HostNetworkConfigFinalizer}, finalizersOf(t, e))
				assert.Equal(t, []time.Duration{tc.wantEnqueue}, e.enqueue.calls)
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

func TestOnChangeKeepsOtherFinalizers(t *testing.T) {
	obj := deletingHNC(time.Second, nil, nil)
	obj.Finalizers = []string{"other", utils.HostNetworkConfigFinalizer}
	e := newEnv(obj)

	_, err := e.handler.OnChange("", obj)
	require.NoError(t, err)
	assert.Equal(t, []string{"other"}, finalizersOf(t, e))
}
