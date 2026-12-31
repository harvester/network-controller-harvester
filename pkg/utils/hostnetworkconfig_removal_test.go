package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestGetHostNetworkConfigRemovalTTL(t *testing.T) {
	hnc := func(v *string) *networkv1.HostNetworkConfig {
		h := &networkv1.HostNetworkConfig{ObjectMeta: metav1.ObjectMeta{Name: "hnc"}}
		if v != nil {
			h.Annotations = map[string]string{KeyHostNetworkConfigRemovalTTL: *v}
		}
		return h
	}
	str := func(s string) *string { return &s }

	tests := []struct {
		name    string
		hnc     *networkv1.HostNetworkConfig
		want    time.Duration
		wantErr bool
	}{
		{"nil object", nil, DefaultHostNetworkConfigRemovalTTL, false},
		{"no annotation", hnc(nil), DefaultHostNetworkConfigRemovalTTL, false},
		{"empty annotation", hnc(str("")), DefaultHostNetworkConfigRemovalTTL, false},
		{"valid", hnc(str("30m")), 30 * time.Minute, false},
		{"lower bound", hnc(str("30s")), MinHostNetworkConfigRemovalTTL, false},
		{"upper bound", hnc(str("24h")), MaxHostNetworkConfigRemovalTTL, false},
		{"not a duration", hnc(str("soon")), DefaultHostNetworkConfigRemovalTTL, true},
		{"too small", hnc(str("1s")), DefaultHostNetworkConfigRemovalTTL, true},
		{"too large", hnc(str("25h")), DefaultHostNetworkConfigRemovalTTL, true},
		{"negative", hnc(str("-5m")), DefaultHostNetworkConfigRemovalTTL, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := GetHostNetworkConfigRemovalTTL(tc.hnc)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantErr, err != nil)
		})
	}
}

func TestHostNetworkConfigNodeCleanedUp(t *testing.T) {
	ready := networkv1.Condition{Type: networkv1.Ready, Status: corev1.ConditionTrue, Message: "ok"}

	assert.False(t, IsHostNetworkConfigNodeCleanedUp(networkv1.HostNetworkConfigNodeStatus{}))
	assert.False(t, IsHostNetworkConfigNodeCleanedUp(networkv1.HostNetworkConfigNodeStatus{Conditions: []networkv1.Condition{ready}}))

	failed := SetHostNetworkConfigNodeCleanedUp([]networkv1.Condition{ready}, false, "CleanupFailed", "boom")
	assert.Len(t, failed, 2)
	assert.False(t, IsHostNetworkConfigNodeCleanedUp(networkv1.HostNetworkConfigNodeStatus{Conditions: failed}))
	assert.Equal(t, ready, failed[0], "other conditions are kept")

	// the CleanedUp condition is replaced, not duplicated
	done := SetHostNetworkConfigNodeCleanedUp(failed, true, "CleanedUp", "done")
	assert.Len(t, done, 2)
	assert.True(t, IsHostNetworkConfigNodeCleanedUp(networkv1.HostNetworkConfigNodeStatus{Conditions: done}))
	assert.Equal(t, "done", done[1].Message)

	// the input is not modified
	assert.Len(t, failed, 2)
	assert.Equal(t, "boom", failed[1].Message)
}
