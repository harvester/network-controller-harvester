package utils

import (
	"fmt"
	"time"

	"github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io"
	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

const (
	// VlanConfigFinalizer is the finalizer which keeps a VlanConfig until every node it matches has
	// torn down its VLAN configuration (its VlanStatus is gone), or the removal TTL expires.
	//
	// It is owned by the manager. The value is the one wrangler generated for the former
	// per-agent OnRemove handler ("wrangler.cattle.io/" + handler name), so the objects which
	// already carry it keep working after an upgrade.
	VlanConfigFinalizer = "wrangler.cattle.io/harvester-network-vlanconfig-controller"

	// KeyRemovalTTL is an optional annotation on an object whose removal is coordinated by the
	// manager, it overrides how long the manager waits for the agents to clean up after a deletion
	// is requested. The value is a Go duration, e.g. "30m".
	KeyRemovalTTL = network.GroupName + "/removal-ttl"

	DefaultRemovalTTL = 10 * time.Minute
	MinRemovalTTL     = 30 * time.Second
	MaxRemovalTTL     = 24 * time.Hour
)

// GetRemovalTTL returns the removal TTL from the annotations. If the annotation is absent, the
// default is returned without error. If it is invalid or out of range, the default is returned
// together with an error describing it, the caller should report it but still can go on.
func GetRemovalTTL(annotations map[string]string) (time.Duration, error) {
	v := annotations[KeyRemovalTTL]
	if v == "" {
		return DefaultRemovalTTL, nil
	}

	ttl, err := time.ParseDuration(v)
	if err != nil {
		return DefaultRemovalTTL, fmt.Errorf("annotation %s value %q is not a duration: %w", KeyRemovalTTL, v, err)
	}
	if ttl < MinRemovalTTL || ttl > MaxRemovalTTL {
		return DefaultRemovalTTL, fmt.Errorf("annotation %s value %q is not in range [%v, %v]", KeyRemovalTTL, v, MinRemovalTTL, MaxRemovalTTL)
	}
	return ttl, nil
}

// GetVlanConfigRemovalTTL returns the removal TTL of the VlanConfig, see GetRemovalTTL.
func GetVlanConfigRemovalTTL(vc *networkv1.VlanConfig) (time.Duration, error) {
	if vc == nil {
		return DefaultRemovalTTL, nil
	}
	return GetRemovalTTL(vc.Annotations)
}
