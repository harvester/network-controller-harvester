//go:build linux

package lldp

import (
	"errors"
	"sync"

	"golang.org/x/sys/unix"
)

const readLimit = 9216

func htons(v uint16) uint16 { return v<<8 | v>>8 }

// discoveryFilter is a classic BPF program that accepts only LLDP frames
// (ethertype 0x88cc) and frames sent to the CDP address 01:00:0c:cc:cc:cc.
// Everything else is dropped in the kernel, so the socket costs next to
// nothing on busy links.
//
// An ETH_P_ALL socket is needed because the frames must be seen before a
// bond or bridge takes them: a Linux bridge forwards (consumes) CDP frames, so
// a socket bound to the 802.2 protocol never receives them.
var discoveryFilter = []unix.SockFilter{
	{Code: 0x28, K: 12},                       // ldh [12]           ethertype
	{Code: 0x15, Jt: 4, Jf: 0, K: 0x88cc},     // jeq #0x88cc       -> accept
	{Code: 0x20, K: 0},                        // ld  [0]            dst MAC bytes 0-3
	{Code: 0x15, Jt: 0, Jf: 3, K: 0x01000ccc}, // jeq #0x01000ccc -> next, else drop
	{Code: 0x28, K: 4},                        // ldh [4]            dst MAC bytes 4-5
	{Code: 0x15, Jt: 0, Jf: 1, K: 0xcccc},     // jeq #0xcccc       -> accept, else drop
	{Code: 0x06, K: readLimit},                // accept
	{Code: 0x06, K: 0},                        // drop
}

type packetConn struct {
	ifIndex int
	fd      int

	mu     sync.Mutex
	closed bool
}

// DialPacket opens a filtered packet socket on the link with the given
// index. It needs CAP_NET_RAW.
func DialPacket(ifIndex int) (Conn, error) {
	fd, err := unix.Socket(unix.AF_PACKET, unix.SOCK_RAW|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (Conn, error) {
		unix.Close(fd)
		return nil, err
	}
	prog := unix.SockFprog{Len: uint16(len(discoveryFilter)), Filter: &discoveryFilter[0]} //nolint:gosec // 8 instructions
	if err := unix.SetsockoptSockFprog(fd, unix.SOL_SOCKET, unix.SO_ATTACH_FILTER, &prog); err != nil {
		return fail(err)
	}
	// Bind only after the filter is attached so that no unfiltered frame is queued.
	if err := unix.Bind(fd, &unix.SockaddrLinklayer{Protocol: htons(unix.ETH_P_ALL), Ifindex: ifIndex}); err != nil {
		return fail(err)
	}
	// Join the group addresses so that NICs that are not in promiscuous mode
	// deliver the frames. The memberships are dropped when the socket closes.
	for _, group := range [][]byte{MulticastLLDP, MulticastCDP} {
		mreq := unix.PacketMreq{Ifindex: int32(ifIndex), Type: unix.PACKET_MR_MULTICAST, Alen: 6} //nolint:gosec // kernel ifindex is an int32
		copy(mreq.Address[:], group)
		if err := unix.SetsockoptPacketMreq(fd, unix.SOL_PACKET, unix.PACKET_ADD_MEMBERSHIP, &mreq); err != nil {
			return fail(err)
		}
	}
	return &packetConn{ifIndex: ifIndex, fd: fd}, nil
}

func (c *packetConn) Read() ([]byte, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("closed")
	}
	fds := []unix.PollFd{{Fd: int32(c.fd), Events: unix.POLLIN}} //nolint:gosec // file descriptors fit in an int32
	c.mu.Unlock()

	n, err := unix.Poll(fds, 1000)
	if err != nil {
		if errors.Is(err, unix.EINTR) {
			return nil, nil
		}
		return nil, err
	}
	if n == 0 || fds[0].Revents&unix.POLLIN == 0 {
		return nil, nil
	}
	buf := make([]byte, readLimit)
	size, from, err := unix.Recvfrom(c.fd, buf, unix.MSG_DONTWAIT)
	if err != nil {
		if errors.Is(err, unix.EAGAIN) {
			return nil, nil
		}
		return nil, err
	}
	// Skip the frames that this node sends itself.
	if ll, ok := from.(*unix.SockaddrLinklayer); ok && ll.Pkttype == unix.PACKET_OUTGOING {
		return nil, nil
	}
	return buf[:size], nil
}

func (c *packetConn) Write(frame []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return errors.New("closed")
	}
	to := &unix.SockaddrLinklayer{Protocol: htons(EtherTypeLLDP), Ifindex: c.ifIndex, Halen: 6}
	copy(to.Addr[:], MulticastLLDP)
	return unix.Sendto(c.fd, frame, 0, to)
}

func (c *packetConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return unix.Close(c.fd)
}
