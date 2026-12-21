package utils

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMgmtVlanFromInterface(t *testing.T) {
	for _, tc := range []struct {
		name string
		vid  uint16
		ok   bool
	}{
		{name: "mgmt-br", vid: 1, ok: true},
		{name: "mgmt-br.1", vid: 1, ok: true},
		{name: "mgmt-br.100", vid: 100, ok: true},
		{name: "mgmt-br.4094", vid: 4094, ok: true},
		{name: "mgmt-br.0"},
		{name: "mgmt-br.4095"},
		{name: "mgmt-br.010"},
		{name: "mgmt-br.x"},
		{name: "mgmt-br."},
		{name: "mgmt-bo"},
		{name: "cn1-br"},
		{name: "cn1-br.100"},
		{name: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vid, ok := MgmtVlanFromInterface(tc.name)
			assert.Equal(t, tc.ok, ok)
			assert.Equal(t, tc.vid, vid)
			assert.Equal(t, tc.ok, IsMgmtInterfaceName(tc.name))
		})
	}
}
