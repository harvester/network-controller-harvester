//go:build !linux

package lldp

import "errors"

// DialPacket is only implemented on Linux.
func DialPacket(_ int) (Conn, error) {
	return nil, errors.New("neighbor discovery is only supported on Linux")
}
