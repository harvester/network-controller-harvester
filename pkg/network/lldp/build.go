package lldp

import (
	"encoding/binary"
	"net"
	"time"
)

// Advertisement is what the node sends about itself on one link.
type Advertisement struct {
	// ChassisID identifies the node. The node name is used so that every
	// NIC of the node reports the same chassis.
	ChassisID         string
	PortName          string
	PortMAC           net.HardwareAddr
	SystemName        string
	SystemDescription string
	ManagementAddress net.IP
	TTL               time.Duration
	MTU               int
}

func appendTLV(b []byte, typ int, v []byte) []byte {
	l := len(v)
	if l > 511 {
		l = 511
		v = v[:511]
	}
	b = binary.BigEndian.AppendUint16(b, uint16(typ&0x7f)<<9|uint16(l)) //nolint:gosec // l <= 511, typ <= 127
	return append(b, v...)
}

// BuildLLDPFrame returns a complete Ethernet frame with the LLDPDU for a.
func BuildLLDPFrame(a *Advertisement) []byte {
	frame := make([]byte, 0, 256)
	frame = append(frame, MulticastLLDP...)
	frame = append(frame, a.PortMAC...)
	frame = binary.BigEndian.AppendUint16(frame, EtherTypeLLDP)

	// Chassis ID, subtype 7 = locally assigned
	frame = appendTLV(frame, lldpTLVChassisID, append([]byte{7}, a.ChassisID...))
	// Port ID, subtype 5 = interface name
	frame = appendTLV(frame, lldpTLVPortID, append([]byte{5}, a.PortName...))
	frame = appendTLV(frame, lldpTLVTTL, binary.BigEndian.AppendUint16(nil, clampUint16(int64(a.TTL/time.Second))))
	frame = appendTLV(frame, lldpTLVPortDesc, []byte(a.PortName))
	if a.SystemName != "" {
		frame = appendTLV(frame, lldpTLVSystemName, []byte(a.SystemName))
	}
	if a.SystemDescription != "" {
		frame = appendTLV(frame, lldpTLVSystemDesc, []byte(a.SystemDescription))
	}
	// Capabilities: bridge + station supported, station enabled
	caps := []byte{0x00, 0x84, 0x00, 0x80}
	frame = appendTLV(frame, lldpTLVSystemCaps, caps)
	if ip4 := a.ManagementAddress.To4(); ip4 != nil {
		v := make([]byte, 0, 2+len(ip4)+6)
		v = append(v, 5, 1)
		v = append(v, ip4...)
		v = append(v, 1, 0, 0, 0, 0, 0) // interface numbering unknown, no OID
		frame = appendTLV(frame, lldpTLVMgmtAddress, v)
	}
	if a.MTU > 0 {
		v := append(ouiIEEE8023[:], 4)
		v = binary.BigEndian.AppendUint16(v, clampUint16(int64(a.MTU)+18))
		frame = appendTLV(frame, lldpTLVOrgSpecific, v)
	}
	frame = appendTLV(frame, lldpTLVEnd, nil)
	return frame
}

func clampUint16(v int64) uint16 {
	switch {
	case v < 0:
		return 0
	case v > 0xffff:
		return 0xffff
	}
	return uint16(v)
}
