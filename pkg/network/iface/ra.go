package iface

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sirupsen/logrus"
)

const ipv6ConfDir = "/proc/sys/net/ipv6/conf"

// raSettings are the per-interface IPv6 settings that let the kernel process Router
// Advertisements (RAs) on a host network interface, in the order they are applied.
//
// DHCPv6 hands out an address without a prefix length, so the address is applied as /128,
// which creates no on-link route. The on-link prefix route comes from the prefix information
// option of the RA. The kernel ignores RAs on an interface with forwarding enabled unless
// accept_ra is 2.
//
// The other two keep the RA from changing more than the on-link route:
//   - accept_ra_defrtr=0: do not install a default route learned from the RA, so the default
//     route of the management network stays unchanged.
//   - autoconf=0: do not generate SLAAC addresses. The agent removes addresses it does not
//     own, so the kernel and the agent would otherwise keep adding and deleting them.
//
// They are applied before accept_ra, so that no default route or SLAAC address can appear
// in between.
var raSettings = []struct{ name, value string }{
	{"accept_ra_defrtr", "0"},
	{"autoconf", "0"},
	{"accept_ra", "2"},
}

// EnableIPv6RouterAdvertisements lets the kernel install the on-link prefix route that a
// Router Advertisement announces on the given interface, see raSettings. It is idempotent.
func EnableIPv6RouterAdvertisements(ifName string) error {
	return enableIPv6RouterAdvertisements(ipv6ConfDir, ifName)
}

// enableIPv6RouterAdvertisements applies raSettings under confDir. The interface name is used
// as one path element, because it can contain dots (<bridge>.<vid>), which sysctl key
// notation would treat as separators.
func enableIPv6RouterAdvertisements(confDir, ifName string) error {
	if ifName == "" || ifName == "." || ifName == ".." || strings.ContainsRune(ifName, '/') {
		return fmt.Errorf("invalid interface name %q", ifName)
	}

	for _, s := range raSettings {
		path := filepath.Join(confDir, ifName, s.name)

		current, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", path, err)
		}
		previous := strings.TrimSpace(string(current))
		if previous == s.value {
			continue
		}
		if err := os.WriteFile(path, []byte(s.value), 0o600); err != nil {
			return fmt.Errorf("failed to set %s to %s: %w", path, s.value, err)
		}
		// Only logged when a value changes, so a reconcile that finds everything in place is silent.
		logrus.Infof("set IPv6 %s of interface %s from %s to %s to accept router advertisements", s.name, ifName, previous, s.value)
	}

	return nil
}
