package utils

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

func TestGetRemovalTTL(t *testing.T) {
	tests := []struct {
		name    string
		value   *string
		want    time.Duration
		wantErr bool
	}{
		{"no annotation", nil, DefaultRemovalTTL, false},
		{"empty annotation", ptr(""), DefaultRemovalTTL, false},
		{"valid", ptr("30m"), 30 * time.Minute, false},
		{"lower bound", ptr("30s"), MinRemovalTTL, false},
		{"upper bound", ptr("24h"), MaxRemovalTTL, false},
		{"not a duration", ptr("soon"), DefaultRemovalTTL, true},
		{"too small", ptr("1s"), DefaultRemovalTTL, true},
		{"too large", ptr("25h"), DefaultRemovalTTL, true},
		{"negative", ptr("-5m"), DefaultRemovalTTL, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var ann map[string]string
			if tc.value != nil {
				ann = map[string]string{KeyRemovalTTL: *tc.value}
			}
			got, err := GetRemovalTTL(ann)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantErr, err != nil)
		})
	}
}

func TestGetVlanConfigRemovalTTL(t *testing.T) {
	got, err := GetVlanConfigRemovalTTL(nil)
	assert.NoError(t, err)
	assert.Equal(t, DefaultRemovalTTL, got)

	vc := &networkv1.VlanConfig{ObjectMeta: metav1.ObjectMeta{Annotations: map[string]string{KeyRemovalTTL: "1h"}}}
	got, err = GetVlanConfigRemovalTTL(vc)
	assert.NoError(t, err)
	assert.Equal(t, time.Hour, got)
}

func ptr(s string) *string { return &s }
