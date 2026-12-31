package utils

import (
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"

	"github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io"
	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
)

const (
	// HostNetworkConfigFinalizer is the finalizer which keeps a HostNetworkConfig until all
	// agents have cleaned up the node-local network configuration.
	//
	// It is owned by the manager. The value is the one wrangler generated for the former
	// per-agent OnRemove handler ("wrangler.cattle.io/" + handler name), so the objects which
	// already carry it keep working after an upgrade.
	HostNetworkConfigFinalizer = "wrangler.cattle.io/harvester-network-hostnetworkconfig-controller"

	// KeyHostNetworkConfigRemovalTTL is an optional annotation on a HostNetworkConfig, it
	// overrides how long the manager waits for the agents to clean up after a deletion is
	// requested. The value is a Go duration, e.g. "30m".
	KeyHostNetworkConfigRemovalTTL = network.GroupName + "/removal-ttl"

	DefaultHostNetworkConfigRemovalTTL = 10 * time.Minute
	MinHostNetworkConfigRemovalTTL     = 30 * time.Second
	MaxHostNetworkConfigRemovalTTL     = 24 * time.Hour
)

// GetHostNetworkConfigRemovalTTL returns the TTL of the HostNetworkConfig removal.
// If the annotation is absent, the default is returned without error. If the annotation is
// invalid or out of range, the default is returned together with an error describing it, the
// caller should report the error but still can go on.
func GetHostNetworkConfigRemovalTTL(hnc *networkv1.HostNetworkConfig) (time.Duration, error) {
	if hnc == nil {
		return DefaultHostNetworkConfigRemovalTTL, nil
	}
	v, ok := hnc.Annotations[KeyHostNetworkConfigRemovalTTL]
	if !ok || v == "" {
		return DefaultHostNetworkConfigRemovalTTL, nil
	}

	ttl, err := time.ParseDuration(v)
	if err != nil {
		return DefaultHostNetworkConfigRemovalTTL, fmt.Errorf("annotation %s value %q is not a duration: %w", KeyHostNetworkConfigRemovalTTL, v, err)
	}
	if ttl < MinHostNetworkConfigRemovalTTL || ttl > MaxHostNetworkConfigRemovalTTL {
		return DefaultHostNetworkConfigRemovalTTL, fmt.Errorf("annotation %s value %q is not in range [%v, %v]",
			KeyHostNetworkConfigRemovalTTL, v, MinHostNetworkConfigRemovalTTL, MaxHostNetworkConfigRemovalTTL)
	}
	return ttl, nil
}

// IsHostNetworkConfigNodeCleanedUp reports whether the node has finished the clean up.
func IsHostNetworkConfigNodeCleanedUp(ns networkv1.HostNetworkConfigNodeStatus) bool {
	for _, c := range ns.Conditions {
		if c.Type == networkv1.CleanedUp {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// SetHostNetworkConfigNodeCleanedUp returns a copy of the conditions where the CleanedUp
// condition is set, other conditions are kept as they are. The whole list is needed because
// a JSON merge patch replaces lists instead of merging them.
func SetHostNetworkConfigNodeCleanedUp(conditions []networkv1.Condition, cleaned bool, reason, message string) []networkv1.Condition {
	status := corev1.ConditionFalse
	if cleaned {
		status = corev1.ConditionTrue
	}
	updated := networkv1.Condition{Type: networkv1.CleanedUp, Status: status, Reason: reason, Message: message}

	out := make([]networkv1.Condition, 0, len(conditions)+1)
	replaced := false
	for _, c := range conditions {
		if c.Type == networkv1.CleanedUp {
			out = append(out, updated)
			replaced = true
			continue
		}
		out = append(out, c)
	}
	if !replaced {
		out = append(out, updated)
	}
	return out
}
