package lldp

import (
	"encoding/hex"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func loadFrame(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/" + name + ".hex")
	require.NoError(t, err)
	b, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	require.NoError(t, err)
	return b
}

// Frames captured on a Harvester node: a MikroTik CRS510 (RouterOS 7.22) and
// an Ubuntu host running lldpd, seen through an unmanaged switch.
func TestParseMikroTikLLDP(t *testing.T) {
	n, err := ParseFrame(loadFrame(t, "mikrotik-lldp"))
	require.NoError(t, err)
	assert.Equal(t, "lldp", n.Protocol)
	assert.Equal(t, "d0:ea:11:5d:d8:2c", n.ChassisID)
	assert.Equal(t, "ether1", n.PortID)
	assert.Equal(t, "ether1", n.PortDescription)
	assert.Equal(t, "MikroTik", n.SystemName)
	assert.Contains(t, n.SystemDescription, "CRS510-8XS-2XQ")
	assert.Equal(t, []string{"10.0.0.6"}, n.ManagementAddresses)
	assert.Equal(t, []string{"bridge", "router"}, n.Capabilities)
	assert.Equal(t, 121*time.Second, n.TTL)
	assert.Equal(t, "d0:ea:11:5d:d8:3c", n.SourceMAC)
}

func TestParseMikroTikCDP(t *testing.T) {
	n, err := ParseFrame(loadFrame(t, "mikrotik-cdp"))
	require.NoError(t, err)
	assert.Equal(t, "cdp", n.Protocol)
	assert.Equal(t, "MikroTik", n.ChassisID)
	assert.Equal(t, "MikroTik", n.SystemName)
	assert.Equal(t, "ether1", n.PortID)
	assert.Equal(t, []string{"10.0.0.6"}, n.ManagementAddresses)
	assert.Equal(t, []string{"router"}, n.Capabilities)
	assert.Contains(t, n.SystemDescription, "7.22.3")
	assert.Equal(t, 121*time.Second, n.TTL)
}

func TestParseLinuxLLDPD(t *testing.T) {
	n, err := ParseFrame(loadFrame(t, "spark2-lldp"))
	require.NoError(t, err)
	assert.Equal(t, "nvidia-spark-2", n.SystemName)
	assert.Equal(t, "4c:bb:47:2d:69:c8", n.PortID)
	assert.Equal(t, "enP7s7", n.PortDescription)
	assert.Equal(t, []string{"192.168.100.11"}, n.ManagementAddresses)
	// lldpd reports the 10GbE RJ45 port of the DGX Spark as MAU type 54
	assert.Equal(t, "10GBASE-T", n.MAUType)
}

func TestBuildAndParseRoundTrip(t *testing.T) {
	a := &Advertisement{
		ChassisID:         "p5820",
		PortName:          "eno1",
		PortMAC:           net.HardwareAddr{0xa4, 0xbb, 0x6d, 0x98, 0xa9, 0x1d},
		SystemName:        "p5820",
		SystemDescription: "Harvester v1.10.0-rc4",
		ManagementAddress: net.ParseIP("10.0.0.238"),
		TTL:               TransmitTTL,
		MTU:               1500,
	}
	n, err := ParseFrame(BuildLLDPFrame(a))
	require.NoError(t, err)
	assert.Equal(t, "p5820", n.ChassisID)
	assert.Equal(t, "eno1", n.PortID)
	assert.Equal(t, "Harvester v1.10.0-rc4", n.SystemDescription)
	assert.Equal(t, []string{"10.0.0.238"}, n.ManagementAddresses)
	assert.Equal(t, 1500, n.MTU)
	assert.Equal(t, []string{"station"}, n.Capabilities)
	assert.Equal(t, 120*time.Second, n.TTL)
}

func TestParseRejectsOtherFrames(t *testing.T) {
	_, err := ParseFrame(make([]byte, 60))
	assert.Error(t, err)
	// truncated LLDPDU
	f := loadFrame(t, "mikrotik-lldp")
	_, err = ParseFrame(f[:20])
	assert.Error(t, err)
}
