package v1beta1

import metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

// +kubebuilder:validation:Enum=up;down;unknown
type LinkState string

const (
	LinkUp      LinkState = "up"
	LinkDown    LinkState = "down"
	LinkUnknown LinkState = "unknown"
)

// +genclient
// +genclient:nonNamespaced
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:resource:shortName=lm;lms,scope=Cluster

type LinkMonitor struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`
	Spec              LinkMonitorSpec `json:"spec"`
	// +optional
	Status LinkMonitorStatus `json:"status"`
}

type LinkMonitorSpec struct {
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// +optional
	TargetLinkRule TargetLinkRule `json:"targetLinkRule,omitempty"`
	// +optional
	// NeighborDiscovery configures LLDP/CDP neighbor discovery on the physical
	// NICs (type device) that this link monitor matches.
	NeighborDiscovery *NeighborDiscovery `json:"neighborDiscovery,omitempty"`
}

// +kubebuilder:validation:Enum=Disabled;Receive;TransmitReceive
type NeighborDiscoveryMode string

const (
	// NeighborDiscoveryDisabled turns neighbor discovery off.
	NeighborDiscoveryDisabled NeighborDiscoveryMode = "Disabled"
	// NeighborDiscoveryReceive listens for LLDP and CDP frames only. Nothing is sent.
	NeighborDiscoveryReceive NeighborDiscoveryMode = "Receive"
	// NeighborDiscoveryTransmitReceive also advertises the node with LLDP so
	// that the switch can show which host and NIC are on each port.
	NeighborDiscoveryTransmitReceive NeighborDiscoveryMode = "TransmitReceive"
)

type NeighborDiscovery struct {
	// +optional
	// Mode defaults to Receive when it is empty.
	Mode NeighborDiscoveryMode `json:"mode,omitempty"`
}

// GetNeighborDiscoveryMode returns the effective neighbor discovery mode.
func (s LinkMonitorSpec) GetNeighborDiscoveryMode() NeighborDiscoveryMode {
	if s.NeighborDiscovery == nil || s.NeighborDiscovery.Mode == "" {
		return NeighborDiscoveryReceive
	}
	return s.NeighborDiscovery.Mode
}

type LinkMonitorStatus struct {
	// +optional
	Conditions []Condition `json:"conditions,omitempty"`
	// +optional
	LinkStatus map[string][]LinkStatus `json:"linkStatus,omitempty"`
}

type TargetLinkRule struct {
	// +optional
	// Support regular expression and empty value means matching all
	TypeRule string `json:"typeRule,omitempty"`
	// +optional
	// Support regular expression and empty value means matching all
	NameRule string `json:"nameRule,omitempty"`
}

type LinkStatus struct {
	Name string `json:"name"`
	// +optional
	Index int `json:"index,omitempty"`
	// +optional
	Type string `json:"type,omitempty"`
	// +optional
	MAC string `json:"mac,omitempty"`
	// +optional
	Promiscuous bool `json:"promiscuous,omitempty"`
	// +optional
	State LinkState `json:"state,omitempty"`
	// +optional
	MasterIndex int `json:"masterIndex,omitempty"`
	// +optional
	// Neighbors lists the devices discovered on this link with LLDP or CDP.
	// More than one neighbor on one physical NIC usually means that a switch
	// without LLDP support is forwarding the frames of other devices.
	Neighbors []LinkNeighbor `json:"neighbors,omitempty"`
}

// +kubebuilder:validation:Enum=lldp;cdp
type NeighborProtocol string

const (
	NeighborProtocolLLDP NeighborProtocol = "lldp"
	NeighborProtocolCDP  NeighborProtocol = "cdp"
)

// LinkNeighbor is a device discovered on a link with LLDP or CDP.
type LinkNeighbor struct {
	Protocol NeighborProtocol `json:"protocol"`
	// +optional
	ChassisID string `json:"chassisID,omitempty"`
	// +optional
	SystemName string `json:"systemName,omitempty"`
	// +optional
	SystemDescription string `json:"systemDescription,omitempty"`
	// +optional
	// PortID is the switch port that the link is connected to.
	PortID string `json:"portID,omitempty"`
	// +optional
	PortDescription string `json:"portDescription,omitempty"`
	// +optional
	ManagementAddresses []string `json:"managementAddresses,omitempty"`
	// +optional
	// VLAN is the port (native) VLAN ID that the neighbor advertises.
	VLAN int `json:"vlan,omitempty"`
	// +optional
	MTU int `json:"mtu,omitempty"`
	// +optional
	// MAUType is the IEEE 802.3 PHY type the neighbor reports for its port, for example 10GBASE-T.
	MAUType string `json:"mauType,omitempty"`
	// +optional
	Capabilities []string `json:"capabilities,omitempty"`
}
