package iface

import (
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
)

func TestRouteStringRoundTrip(t *testing.T) {
	_, dst, err := net.ParseCIDR("10.1.0.0/24")
	assert.NoError(t, err)
	route := netlink.Route{Dst: dst, Gw: net.ParseIP("10.1.0.1"), LinkIndex: 3}

	s, err := Route2String(route)
	assert.NoError(t, err)

	got, err := String2Route(s)
	assert.NoError(t, err)
	assert.Equal(t, dst.String(), got.Dst.String())
	assert.True(t, got.Gw.Equal(route.Gw))
	assert.Equal(t, 3, got.LinkIndex)

	_, err = String2Route("not json")
	assert.Error(t, err)
}

func TestIsKernelConflictError(t *testing.T) {
	assert.False(t, isKernelConflictError(nil))
	assert.False(t, isKernelConflictError(errors.New("no such device")))
	for _, msg := range []string{"Device is busy", "resource temporarily unavailable", "Operation already in progress", "file exists"} {
		assert.True(t, isKernelConflictError(errors.New(msg)), msg)
		assert.True(t, isKernelConflictError(fmt.Errorf("wrapped: %w", errors.New(msg))), msg)
	}
}

func TestCompareBond(t *testing.T) {
	mk := func(mutate func(*netlink.Bond)) *netlink.Bond {
		b := netlink.NewLinkBond(netlink.LinkAttrs{Name: "bond0", MTU: 1500, TxQLen: 1000})
		b.Mode = netlink.BOND_MODE_ACTIVE_BACKUP
		b.Miimon = 100
		if mutate != nil {
			mutate(b)
		}
		return b
	}
	old := mk(nil)

	tests := []struct {
		name string
		new  *netlink.Bond
		want bool
	}{
		{"identical", mk(nil), true},
		{"name differs", mk(func(b *netlink.Bond) { b.Name = "bond1" }), false},
		{"mode differs", mk(func(b *netlink.Bond) { b.Mode = netlink.BOND_MODE_802_3AD }), false},
		{"mtu differs", mk(func(b *netlink.Bond) { b.MTU = 9000 }), false},
		{"mtu omitted is ignored", mk(func(b *netlink.Bond) { b.MTU = 0 }), true},
		{"txqlen differs", mk(func(b *netlink.Bond) { b.TxQLen = 500 }), false},
		{"txqlen -1 is ignored", mk(func(b *netlink.Bond) { b.TxQLen = -1 }), true},
		{"miimon differs", mk(func(b *netlink.Bond) { b.Miimon = 50 }), false},
		{"miimon -1 means default", mk(func(b *netlink.Bond) { b.Miimon = -1 }), utils.DefaultValueMiimon == 100},
		{"hw addr differs", mk(func(b *netlink.Bond) { b.HardwareAddr = net.HardwareAddr{0, 1, 2, 3, 4, 5} }), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, compareBond(old, tc.new))
		})
	}
}

func TestMultiFamilyIPConstructors(t *testing.T) {
	m := NewMultiFamilyIP()
	assert.NotNil(t, m.MultiFamilyIP)
	assert.Nil(t, m.IPv4)
	assert.Nil(t, m.IPv6)

	static := &networkv1.MultiFamilyIP{IPv4: ptrAddr("192.168.1.2/24")}
	assert.Same(t, static, NewMultiFamilyIPWithLeaseFromStaticIPs(static).MultiFamilyIP)

	v4 := ptrAddr("192.168.1.2/24")
	m = NewMultiFamilyIPWithLeaseFromIPv4(v4)
	assert.Same(t, v4, m.IPv4)
	assert.Nil(t, m.IPv6)
	assert.Zero(t, m.V6PreferredLifetime)

	v6 := ptrAddr("192.168.1.2/24")
	m = NewMultiFamilyIPWithLeaseFromIPv6(v6, time.Hour, 2*time.Hour)
	assert.Same(t, v6, m.IPv6)
	assert.Nil(t, m.IPv4)
	assert.Equal(t, time.Hour, m.V6PreferredLifetime)
	assert.Equal(t, 2*time.Hour, m.V6ValidLifetime)
}

func ptrAddr(s string) *networkv1.IPAddr {
	a := networkv1.IPAddr(s)
	return &a
}
