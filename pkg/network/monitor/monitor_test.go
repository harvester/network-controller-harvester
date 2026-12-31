package monitor

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/vishvananda/netlink"

	"github.com/harvester/harvester-network-controller/pkg/network/iface"
)

func bridgeLink(name string) netlink.Link {
	return &netlink.Bridge{LinkAttrs: netlink.LinkAttrs{Name: name}}
}

func TestPatternMatch(t *testing.T) {
	loopback := &netlink.Dummy{LinkAttrs: netlink.LinkAttrs{Name: "lo", EncapType: iface.TypeLoopback}}

	tests := []struct {
		name    string
		pattern *Pattern
		link    netlink.Link
		want    bool
		wantErr bool
	}{
		{"empty pattern matches anything", NewPattern("", ""), bridgeLink("br0"), true, false},
		{"loopback is always ignored", NewPattern("", ""), loopback, false, false},
		{"type match", NewPattern("^bridge$", ""), bridgeLink("br0"), true, false},
		{"type mismatch", NewPattern("^bond$", ""), bridgeLink("br0"), false, false},
		{"name match", NewPattern("", "-br$"), bridgeLink("cn1-br"), true, false},
		{"name mismatch", NewPattern("", "-br$"), bridgeLink("eth0"), false, false},
		{"type and name must both match", NewPattern("^bridge$", "^eth"), bridgeLink("br0"), false, false},
		{"invalid name regexp", NewPattern("", "("), bridgeLink("br0"), false, true},
		{"invalid type regexp", NewPattern("(", ""), bridgeLink("br0"), false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := tc.pattern.match(tc.link)
			assert.Equal(t, tc.want, got)
			assert.Equal(t, tc.wantErr, err != nil)
		})
	}
}

func TestMonitorPatterns(t *testing.T) {
	m := NewMonitor(&Handler{})
	assert.Nil(t, m.GetPattern("k"))

	p := NewPattern("^bridge$", "-br$")
	m.AddPattern("k", p)
	assert.Same(t, p, m.GetPattern("k"))

	ok, key, err := m.match(bridgeLink("cn1-br"))
	assert.NoError(t, err)
	assert.True(t, ok)
	assert.Equal(t, "k", key)

	ok, key, err = m.match(bridgeLink("eth0"))
	assert.NoError(t, err)
	assert.False(t, ok)
	assert.Empty(t, key)

	m.AddPattern("bad", NewPattern("", "("))
	_, _, err = m.match(bridgeLink("eth0"))
	assert.Error(t, err)

	m.DeletePattern("k")
	m.DeletePattern("bad")
	assert.Nil(t, m.GetPattern("k"))
	ok, _, err = m.match(bridgeLink("cn1-br"))
	assert.NoError(t, err)
	assert.False(t, ok)
}
