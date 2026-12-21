package utils

import (
	"strconv"
	"strings"

	"github.com/harvester/webhook/pkg/server/admission"
)

const (
	ManagementClusterNetworkName = "mgmt"
	MgmtVlanConfigPrefix         = "mgmt-vlanconfig-"
)

func IsManagementClusterNetwork(cnName string) bool {
	return cnName == ManagementClusterNetworkName
}

func IsUserRequestForMgmtCluster(req *admission.Request, clusterNetwork string) bool {
	if clusterNetwork != ManagementClusterNetworkName {
		return false
	}

	if req != nil && !req.IsFromController() {
		return true
	}

	return false
}

func GetMgmtVlanConfigName(nodeName string) string {
	return MgmtVlanConfigPrefix + nodeName
}

// KeyMgmtInterface is an annotation on the mgmt ClusterNetwork recording the
// management interface, e.g. mgmt-br (untagged) or mgmt-br.100. The management
// VLAN is the same on every node; the network controller agent detects it and
// publishes it once, so consumers such as the HostNetworkConfig webhook do not
// need to inspect nodes.
const KeyMgmtInterface = "network.harvesterhci.io/mgmt-interface"

// MgmtVlanFromInterface returns the management VLAN for a management interface
// name: mgmt-br is the untagged (native) VLAN 1, mgmt-br.<vid> is <vid>. It
// returns false for any other name.
func MgmtVlanFromInterface(name string) (uint16, bool) {
	if name == ManagementClusterNetworkDevicePrefix {
		return DefaultVlanID, true
	}
	vidStr, ok := strings.CutPrefix(name, ManagementClusterNetworkVlanDevicePrefix)
	if !ok {
		return 0, false
	}
	vid, err := strconv.ParseUint(vidStr, 10, 16)
	if err != nil || vid < DefaultVlanID || vid > MaxVlanID || strconv.FormatUint(vid, 10) != vidStr {
		return 0, false
	}
	return uint16(vid), true
}

// IsMgmtInterfaceName reports whether name is mgmt-br or mgmt-br.<vid>.
func IsMgmtInterfaceName(name string) bool {
	_, ok := MgmtVlanFromInterface(name)
	return ok
}
