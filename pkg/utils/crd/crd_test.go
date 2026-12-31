package crd

import "testing"

func TestGetCRDName(t *testing.T) {
	if got := getCRDName("vlanconfigs", "network.harvesterhci.io"); got != "vlanconfigs.network.harvesterhci.io" {
		t.Fatalf("unexpected crd name %q", got)
	}
}
