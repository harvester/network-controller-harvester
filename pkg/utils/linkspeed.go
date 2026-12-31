package utils

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// SysClassNetPath is the sysfs directory that lists network interfaces. It is
// a variable so tests can point it at a fake tree.
var SysClassNetPath = "/sys/class/net"

// GetLinkSpeed returns the negotiated speed of a link in Mb/s, as reported by
// the kernel in /sys/class/net/<name>/speed. It returns 0 when the speed is
// unknown: the link has no carrier, the driver does not report a speed (for
// example some virtual NICs), or the file cannot be read.
func GetLinkSpeed(name string) int {
	b, err := os.ReadFile(filepath.Join(SysClassNetPath, name, "speed"))
	if err != nil {
		return 0
	}
	speed, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	// The kernel reports SPEED_UNKNOWN as -1; some drivers print it unsigned.
	if err != nil || speed <= 0 || speed >= math.MaxUint32 {
		return 0
	}
	return int(speed)
}
