package utils

import (
	"fmt"
	"strings"
)

const (
	BridgeSuffix       = "-br"
	BondSuffix         = "-bo"
	DefaultValueMiimon = 100

	LenOfBridgeSuffix = 3 // length of BridgeSuffix
	LenOfBondSuffix   = 3 // length of BondSuffix

	MaxDeviceNameLen = 15

	VlanSubInterfaceSpliter = "."

	// format: e.g. mgmt-br.2025
	ManagementClusterNetworkVlanDevicePrefix = ManagementClusterNetworkName + BridgeSuffix + VlanSubInterfaceSpliter

	// format: e.g. mgmt-br
	ManagementClusterNetworkDevicePrefix = ManagementClusterNetworkName + BridgeSuffix

	// format: e.g. mgmt-bo
	ManagementClusterNetworkBondDevicePrefix = ManagementClusterNetworkName + BondSuffix
)

func HasMgmtClusterNetworkVlanDevicePrefix(link string) bool {
	return strings.HasPrefix(link, ManagementClusterNetworkVlanDevicePrefix)
}

func HasMgmtClusterNetworkBridgePrefix(link string) bool {
	return strings.HasPrefix(link, ManagementClusterNetworkDevicePrefix)
}

// e.g. cn2-br.2025 is a valid vlan sub interface, and the device prefix is `cn2-br.`
func GetClusterNetworkDevicePrefix(cnName string) string {
	return fmt.Sprintf("%s%s%s", cnName, BridgeSuffix, VlanSubInterfaceSpliter)
}

// e.g. cn2-br.2025
func GetClusterNetworkBrVlanDevice(cnBrName string, vlanId uint16) string {
	return fmt.Sprintf("%s%s%s", cnBrName, VlanSubInterfaceSpliter, fmt.Sprint(vlanId))
}

// e.g. cn2-br.2025
func GetClusterNetworkVlanDevice(cnName string, vlanId uint16) string {
	return fmt.Sprintf("%s%s", GetClusterNetworkDevicePrefix(cnName), fmt.Sprint(vlanId))
}

// IsNativeHostNetworkVlan reports whether a HostNetworkConfig on vlanId uses the
// cluster network bridge itself instead of a VLAN subinterface: VLAN 0 (untagged)
// and VLAN 1 (the bridge's native VLAN).
//
// The bridge's own port has VLAN 1 as PVID and egress untagged: untagged frames are
// assigned VLAN 1, and the bridge removes the tag before delivering frames to the
// host. They arrive on the bridge, never on an 802.1Q subinterface, so untagged and
// VLAN 1 are the same traffic as far as the host is concerned.
func IsNativeHostNetworkVlan(vlanId uint16) bool {
	return vlanId == MinVlanID || vlanId == DefaultVlanID
}

// SameHostNetworkVlan reports whether two HostNetworkConfig VLAN IDs on one cluster
// network use the same host interface: both untagged/native (0 or 1), or equal.
func SameHostNetworkVlan(a, b uint16) bool {
	return a == b || (IsNativeHostNetworkVlan(a) && IsNativeHostNetworkVlan(b))
}

// GetHostNetworkDevice returns the host interface that holds the addresses of a
// HostNetworkConfig on bridge cnBrName: the bridge itself for untagged (0) and native
// VLAN 1 (e.g. cn2-br), otherwise its VLAN subinterface (e.g. cn2-br.2025).
func GetHostNetworkDevice(cnBrName string, vlanId uint16) string {
	if IsNativeHostNetworkVlan(vlanId) {
		return cnBrName
	}
	return GetClusterNetworkBrVlanDevice(cnBrName, vlanId)
}

// GetClusterNetworkHostDevice is GetHostNetworkDevice keyed by cluster network name,
// for consumers such as Harvester that need the interface name (e.g. for kube-vip).
func GetClusterNetworkHostDevice(cnName string, vlanId uint16) string {
	return GetHostNetworkDevice(GenerateBridgeName(cnName), vlanId)
}

func HasClusterNetworkDevicePrefix(link, prefix string) bool {
	return strings.HasPrefix(link, prefix)
}

func IsBridgeNameValid(brName string) (bool, error) {
	lenOfBrName := len(brName)
	if lenOfBrName <= LenOfBridgeSuffix {
		return false, fmt.Errorf("the length of bridge name %v is less than %v", brName, LenOfBridgeSuffix)
	}
	if lenOfBrName > MaxDeviceNameLen {
		return false, fmt.Errorf("the length of the bridge name %v can't be more than %v", brName, MaxDeviceNameLen)
	}
	if !strings.HasSuffix(brName, BridgeSuffix) {
		return false, fmt.Errorf("the bridge name %v does not include suffix %v", brName, BridgeSuffix)
	}
	return true, nil
}

func GetClusterNetworkFromBridgeName(brName string) (string, error) {
	if _, err := IsBridgeNameValid(brName); err != nil {
		return "", err
	}
	return brName[:len(brName)-LenOfBridgeSuffix], nil
}

// check if the bridge name is valid
func CheckBridgeName(brName string) error {
	_, err := IsBridgeNameValid(brName)
	return err
}

// get the bridge name exclude the suffix
func GetBridgeNamePrefix(brName string) (string, error) {
	return GetClusterNetworkFromBridgeName(brName)
}

func generateName(prefix, suffix string, lenOfSufix int) string {
	maxPrefixLen := MaxDeviceNameLen - lenOfSufix
	if len(prefix) > maxPrefixLen {
		return prefix[:maxPrefixLen] + suffix
	}
	return prefix + suffix
}

func GenerateBridgeName(prefix string) string {
	return generateName(prefix, BridgeSuffix, LenOfBridgeSuffix)
}

func GenerateBondName(prefix string) string {
	return generateName(prefix, BondSuffix, LenOfBondSuffix)
}

func IsHostNetworkIntfNameValid(cn string, vlanid uint16) error {
	vlanIntfName := GetClusterNetworkVlanDevice(cn, vlanid)

	if len(vlanIntfName) > MaxDeviceNameLen {
		return fmt.Errorf("host network interface name %v length %d is more than %d", vlanIntfName, len(vlanIntfName), MaxDeviceNameLen)
	}

	return nil
}
