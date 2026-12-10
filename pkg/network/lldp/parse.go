// Package lldp discovers the switches (and other devices) attached to the
// physical NICs of a node by listening for LLDP (IEEE 802.1AB) and CDP
// (Cisco Discovery Protocol) frames, and can advertise the node with LLDP.
package lldp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"time"
)

const (
	// EtherTypeLLDP is the ethertype of LLDP frames.
	EtherTypeLLDP = 0x88cc

	ethHeaderLen = 14
)

var (
	// MulticastLLDP is the nearest-bridge LLDP destination address. Standard
	// 802.1D bridges never forward frames sent to it.
	MulticastLLDP = net.HardwareAddr{0x01, 0x80, 0xc2, 0x00, 0x00, 0x0e}
	// MulticastCDP is the CDP/VTP/DTP destination address.
	MulticastCDP = net.HardwareAddr{0x01, 0x00, 0x0c, 0xcc, 0xcc, 0xcc}

	errNotDiscovery = errors.New("not an LLDP or CDP frame")
)

// Neighbor is a device discovered on a link.
type Neighbor struct {
	Protocol            string
	SourceMAC           string
	ChassisID           string
	SystemName          string
	SystemDescription   string
	PortID              string
	PortDescription     string
	ManagementAddresses []string
	VLAN                int
	MTU                 int
	MAUType             string
	Capabilities        []string
	// TTL is how long the information stays valid. A TTL of zero is a
	// shutdown notice: the neighbor must be removed.
	TTL time.Duration
}

// Key identifies a neighbor on one link.
func (n *Neighbor) Key() string {
	return n.Protocol + "|" + n.ChassisID + "|" + n.PortID
}

// ParseFrame decodes an Ethernet frame (starting with the destination MAC)
// that carries LLDP or CDP.
func ParseFrame(frame []byte) (*Neighbor, error) {
	if len(frame) < ethHeaderLen {
		return nil, errNotDiscovery
	}
	dst := net.HardwareAddr(frame[0:6])
	src := net.HardwareAddr(frame[6:12]).String()
	etherType := binary.BigEndian.Uint16(frame[12:14])

	switch {
	case etherType == EtherTypeLLDP:
		n, err := ParseLLDP(frame[ethHeaderLen:])
		if err != nil {
			return nil, err
		}
		n.SourceMAC = src
		return n, nil
	case etherType <= 1500 && dst.String() == MulticastCDP.String():
		// 802.3 length field + LLC/SNAP: AA AA 03, OUI 00 00 0C, PID 0x2000
		llc := frame[ethHeaderLen:]
		if len(llc) < 8 || llc[0] != 0xaa || llc[1] != 0xaa || llc[2] != 0x03 ||
			llc[3] != 0 || llc[4] != 0 || llc[5] != 0x0c || binary.BigEndian.Uint16(llc[6:8]) != 0x2000 {
			return nil, errNotDiscovery
		}
		end := len(llc)
		if l := int(etherType); l <= len(llc) {
			end = l
		}
		n, err := ParseCDP(llc[8:end])
		if err != nil {
			return nil, err
		}
		n.SourceMAC = src
		return n, nil
	}
	return nil, errNotDiscovery
}

// LLDP TLV types
const (
	lldpTLVEnd         = 0
	lldpTLVChassisID   = 1
	lldpTLVPortID      = 2
	lldpTLVTTL         = 3
	lldpTLVPortDesc    = 4
	lldpTLVSystemName  = 5
	lldpTLVSystemDesc  = 6
	lldpTLVSystemCaps  = 7
	lldpTLVMgmtAddress = 8
	lldpTLVOrgSpecific = 127
)

var lldpCapabilityNames = []string{
	"other", "repeater", "bridge", "wlan-ap", "router", "telephone",
	"docsis", "station", "c-vlan", "s-vlan", "two-port-mac-relay",
}

// ParseLLDP decodes an LLDPDU (the payload after the Ethernet header).
func ParseLLDP(b []byte) (*Neighbor, error) {
	n := &Neighbor{Protocol: "lldp"}
	seen := 0
	for len(b) >= 2 {
		hdr := binary.BigEndian.Uint16(b[0:2])
		typ := int(hdr >> 9)
		l := int(hdr & 0x1ff)
		if len(b) < 2+l {
			return nil, fmt.Errorf("truncated LLDP TLV type %d", typ)
		}
		v := b[2 : 2+l]
		b = b[2+l:]
		seen++

		switch typ {
		case lldpTLVEnd:
			b = nil
		case lldpTLVChassisID:
			if l < 2 {
				return nil, errors.New("short chassis ID TLV")
			}
			n.ChassisID = decodeLLDPID(v[0], v[1:], true)
		case lldpTLVPortID:
			if l < 2 {
				return nil, errors.New("short port ID TLV")
			}
			n.PortID = decodeLLDPID(v[0], v[1:], false)
		case lldpTLVTTL:
			if l >= 2 {
				n.TTL = time.Duration(binary.BigEndian.Uint16(v)) * time.Second
			}
		case lldpTLVPortDesc:
			n.PortDescription = cleanString(v)
		case lldpTLVSystemName:
			n.SystemName = cleanString(v)
		case lldpTLVSystemDesc:
			n.SystemDescription = cleanString(v)
		case lldpTLVSystemCaps:
			if l >= 4 {
				enabled := binary.BigEndian.Uint16(v[2:4])
				n.Capabilities = capabilityList(enabled, lldpCapabilityNames)
			}
		case lldpTLVMgmtAddress:
			if addr := decodeLLDPMgmtAddress(v); addr != "" {
				n.ManagementAddresses = appendUnique(n.ManagementAddresses, addr)
			}
		case lldpTLVOrgSpecific:
			parseLLDPOrgSpecific(n, v)
		}
	}
	if seen < 3 || n.ChassisID == "" || n.PortID == "" {
		return nil, errors.New("LLDPDU is missing mandatory TLVs")
	}
	return n, nil
}

func decodeLLDPID(subtype byte, v []byte, chassis bool) string {
	// Chassis ID subtypes: 4 = MAC, 5 = network address. Port ID subtypes: 3 = MAC, 4 = network address.
	macSubtype, addrSubtype := byte(3), byte(4)
	if chassis {
		macSubtype, addrSubtype = 4, 5
	}
	switch {
	case subtype == macSubtype && len(v) == 6:
		return net.HardwareAddr(v).String()
	case subtype == addrSubtype && len(v) >= 1:
		if ip := decodeAddress(v[0], v[1:]); ip != "" {
			return ip
		}
	}
	return cleanString(v)
}

// decodeAddress decodes an IANA address family number + address.
func decodeAddress(afi byte, v []byte) string {
	switch {
	case afi == 1 && len(v) == 4, afi == 2 && len(v) == 16:
		return net.IP(v).String()
	case afi == 6 && len(v) == 6:
		return net.HardwareAddr(v).String()
	}
	return ""
}

func decodeLLDPMgmtAddress(v []byte) string {
	if len(v) < 2 {
		return ""
	}
	alen := int(v[0]) // includes the subtype byte
	if alen < 2 || len(v) < 1+alen {
		return ""
	}
	addr := decodeAddress(v[1], v[2:1+alen])
	// IPv6 link-local addresses are not useful to an operator.
	if ip := net.ParseIP(addr); ip != nil && ip.IsLinkLocalUnicast() {
		return ""
	}
	return addr
}

var (
	ouiIEEE8021 = [3]byte{0x00, 0x80, 0xc2}
	ouiIEEE8023 = [3]byte{0x00, 0x12, 0x0f}
)

func parseLLDPOrgSpecific(n *Neighbor, v []byte) {
	if len(v) < 4 {
		return
	}
	oui := [3]byte{v[0], v[1], v[2]}
	subtype := v[3]
	data := v[4:]
	switch oui {
	case ouiIEEE8021:
		if subtype == 1 && len(data) >= 2 { // Port VLAN ID
			n.VLAN = int(binary.BigEndian.Uint16(data))
		}
	case ouiIEEE8023:
		switch {
		case subtype == 1 && len(data) >= 5: // MAC/PHY configuration/status
			n.MAUType = mauTypeName(binary.BigEndian.Uint16(data[3:5]))
		case subtype == 4 && len(data) >= 2: // Maximum frame size
			// The TLV carries the max frame size including the 18 byte Ethernet header + FCS.
			if mfs := int(binary.BigEndian.Uint16(data)); mfs > 18 {
				n.MTU = mfs - 18
			}
		}
	}
}

// mauTypeName maps the dot3MauType values (RFC 4836 and later IANA
// additions) that are common on server links to readable names.
func mauTypeName(t uint16) string {
	// Values from RFC 3636 / RFC 4836 (IANA-MAU-MIB). Unknown values are shown as numbers.
	names := map[uint16]string{
		10: "10BASE-T half duplex", 11: "10BASE-T full duplex",
		15: "100BASE-TX half duplex", 16: "100BASE-TX full duplex",
		17: "100BASE-FX half duplex", 18: "100BASE-FX full duplex",
		21: "1000BASE-X half duplex", 22: "1000BASE-X full duplex",
		23: "1000BASE-LX half duplex", 24: "1000BASE-LX full duplex",
		25: "1000BASE-SX half duplex", 26: "1000BASE-SX full duplex",
		27: "1000BASE-CX half duplex", 28: "1000BASE-CX full duplex",
		29: "1000BASE-T half duplex", 30: "1000BASE-T full duplex",
		31: "10GBASE-X", 32: "10GBASE-LX4", 33: "10GBASE-R", 34: "10GBASE-ER",
		35: "10GBASE-LR", 36: "10GBASE-SR", 37: "10GBASE-W", 38: "10GBASE-EW",
		39: "10GBASE-LW", 40: "10GBASE-SW", 41: "10GBASE-CX4",
		54: "10GBASE-T", 55: "10GBASE-LRM", 56: "1000BASE-KX", 57: "10GBASE-KX4", 58: "10GBASE-KR",
	}
	if name, ok := names[t]; ok {
		return name
	}
	return fmt.Sprintf("MAU type %d", t)
}

// CDP TLV types
const (
	cdpTLVDeviceID   = 0x0001
	cdpTLVAddress    = 0x0002
	cdpTLVPortID     = 0x0003
	cdpTLVCaps       = 0x0004
	cdpTLVVersion    = 0x0005
	cdpTLVPlatform   = 0x0006
	cdpTLVNativeVLAN = 0x000a
	cdpTLVDuplex     = 0x000b
	cdpTLVMTU        = 0x0011
	cdpTLVMgmtAddr   = 0x0016
)

var cdpCapabilityNames = []string{
	"router", "trans-bridge", "source-route-bridge", "switch", "host", "igmp", "repeater",
}

// ParseCDP decodes a CDP PDU (version, TTL, checksum, TLVs).
func ParseCDP(b []byte) (*Neighbor, error) {
	if len(b) < 4 {
		return nil, errors.New("short CDP header")
	}
	n := &Neighbor{Protocol: "cdp", TTL: time.Duration(b[1]) * time.Second}
	platform := ""
	b = b[4:]
	for len(b) >= 4 {
		typ := binary.BigEndian.Uint16(b[0:2])
		l := int(binary.BigEndian.Uint16(b[2:4]))
		if l < 4 || len(b) < l {
			return nil, fmt.Errorf("bad CDP TLV type %d length %d", typ, l)
		}
		v := b[4:l]
		b = b[l:]
		switch typ {
		case cdpTLVDeviceID:
			n.ChassisID = cleanString(v)
			n.SystemName = n.ChassisID
		case cdpTLVPortID:
			n.PortID = cleanString(v)
		case cdpTLVVersion:
			n.SystemDescription = cleanString(v)
		case cdpTLVPlatform:
			platform = cleanString(v)
		case cdpTLVCaps:
			if len(v) >= 4 {
				n.Capabilities = capabilityList(binary.BigEndian.Uint16(v[2:4]), cdpCapabilityNames)
			}
		case cdpTLVAddress, cdpTLVMgmtAddr:
			for _, a := range decodeCDPAddresses(v) {
				n.ManagementAddresses = appendUnique(n.ManagementAddresses, a)
			}
		case cdpTLVNativeVLAN:
			if len(v) >= 2 {
				n.VLAN = int(binary.BigEndian.Uint16(v))
			}
		case cdpTLVMTU:
			if len(v) >= 4 {
				n.MTU = int(binary.BigEndian.Uint32(v))
			}
		case cdpTLVDuplex:
			if len(v) >= 1 && n.MAUType == "" {
				if v[0] == 1 {
					n.MAUType = "full duplex"
				} else {
					n.MAUType = "half duplex"
				}
			}
		}
	}
	if platform != "" {
		if n.SystemDescription == "" {
			n.SystemDescription = platform
		} else if !strings.Contains(n.SystemDescription, platform) {
			n.SystemDescription = platform + " " + n.SystemDescription
		}
	}
	if n.ChassisID == "" {
		return nil, errors.New("CDP PDU has no device ID")
	}
	return n, nil
}

func decodeCDPAddresses(v []byte) []string {
	if len(v) < 4 {
		return nil
	}
	count := int(binary.BigEndian.Uint32(v[0:4]))
	v = v[4:]
	var out []string
	for i := 0; i < count && len(v) >= 2; i++ {
		ptype := v[0]
		plen := int(v[1])
		if len(v) < 2+plen+2 {
			break
		}
		proto := v[2 : 2+plen]
		alen := int(binary.BigEndian.Uint16(v[2+plen : 4+plen]))
		if len(v) < 4+plen+alen {
			break
		}
		addr := v[4+plen : 4+plen+alen]
		v = v[4+plen+alen:]
		// NLPID 0xcc = IPv4; 802.2 with the IPv6 ethertype = IPv6
		if ptype == 1 && plen == 1 && proto[0] == 0xcc && alen == 4 {
			out = append(out, net.IP(addr).String())
		} else if ptype == 2 && alen == 16 {
			if ip := net.IP(addr); !ip.IsLinkLocalUnicast() {
				out = append(out, ip.String())
			}
		}
	}
	return out
}

func capabilityList(bits uint16, names []string) []string {
	var out []string
	for i, name := range names {
		if bits&(1<<uint(i)) != 0 {
			out = append(out, name)
		}
	}
	return out
}

func cleanString(v []byte) string {
	s := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, string(v))
	return strings.TrimSpace(s)
}

func appendUnique(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	list = append(list, s)
	sort.Strings(list)
	return list
}
