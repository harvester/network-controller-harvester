package vmgetter

import (
	"errors"
	"testing"

	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"

	ctlkubevirtv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/kubevirt.io/v1"
)

type mockVMCache struct {
	ctlkubevirtv1.VirtualMachineCache
	byKey map[string][]*kubevirtv1.VirtualMachine
	err   error
}

func (m *mockVMCache) GetByIndex(_, key string) ([]*kubevirtv1.VirtualMachine, error) {
	if m.err != nil {
		return nil, m.err
	}
	return m.byKey[key], nil
}

func newVM(ns, name string) *kubevirtv1.VirtualMachine {
	return &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
}

func newNad(ns, name string) *nadv1.NetworkAttachmentDefinition {
	return &nadv1.NetworkAttachmentDefinition{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name}}
}

func TestWhoUseNad(t *testing.T) {
	cache := &mockVMCache{byKey: map[string][]*kubevirtv1.VirtualMachine{
		"default/nad1": {newVM("default", "vm-full")},
		// short name matches: only the VM in the same namespace counts
		"nad1": {newVM("default", "vm-short"), newVM("other", "vm-other-ns")},
	}}
	g := NewVMGetter(cache)

	vms, err := g.WhoUseNad(newNad("default", "nad1"))
	assert.NoError(t, err)
	assert.Len(t, vms, 2)
	assert.Equal(t, "vm-full", vms[0].Name)
	assert.Equal(t, "vm-short", vms[1].Name)

	vms, err = g.WhoUseNad(newNad("default", "unknown"))
	assert.NoError(t, err)
	assert.Empty(t, vms)
}

func TestWhoUseNadError(t *testing.T) {
	g := NewVMGetter(&mockVMCache{err: errors.New("boom")})
	_, err := g.WhoUseNad(newNad("default", "nad1"))
	assert.ErrorContains(t, err, "boom")

	_, err = g.WhoUseNads([]*nadv1.NetworkAttachmentDefinition{newNad("default", "nad1")})
	assert.Error(t, err)

	_, err = g.VMNamesWhoUseNad(newNad("default", "nad1"))
	assert.Error(t, err)

	_, err = g.VMNamesWhoUseNads([]*nadv1.NetworkAttachmentDefinition{newNad("default", "nad1")})
	assert.Error(t, err)
}

func TestVMNamesWhoUseNad(t *testing.T) {
	cache := &mockVMCache{byKey: map[string][]*kubevirtv1.VirtualMachine{
		"default/nad1": {newVM("default", "vm1")},
	}}
	g := NewVMGetter(cache)

	names, err := g.VMNamesWhoUseNad(newNad("default", "nad1"))
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vm1"}, names)

	names, err = g.VMNamesWhoUseNad(newNad("default", "none"))
	assert.NoError(t, err)
	assert.Nil(t, names)
}

func TestWhoUseNadsAndNames(t *testing.T) {
	shared := newVM("default", "shared")
	cache := &mockVMCache{byKey: map[string][]*kubevirtv1.VirtualMachine{
		"default/nad1": {newVM("default", "vm1"), shared}, // unsorted on purpose, so a missing sort is caught
		"default/nad2": {shared},
	}}
	g := NewVMGetter(cache)
	nads := []*nadv1.NetworkAttachmentDefinition{newNad("default", "nad1"), newNad("default", "nad2")}

	vms, err := g.WhoUseNads(nads)
	assert.NoError(t, err)
	assert.Len(t, vms, 3, "duplicates are kept")

	names, err := g.VMNamesWhoUseNads(nads)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/shared", "default/vm1"}, names, "deduplicated and sorted")

	// no vm
	names, err = g.VMNamesWhoUseNads([]*nadv1.NetworkAttachmentDefinition{newNad("default", "none")})
	assert.NoError(t, err)
	assert.Nil(t, names)

	// single vm
	names, err = g.VMNamesWhoUseNads([]*nadv1.NetworkAttachmentDefinition{newNad("default", "nad2")})
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/shared"}, names)

	// empty input
	vms, err = g.WhoUseNads(nil)
	assert.NoError(t, err)
	assert.Empty(t, vms)
}

func TestGenerateVMNameList(t *testing.T) {
	assert.Nil(t, generateVMNameList(nil))
	assert.Equal(t, []string{"a/b", "c/d"}, generateVMNameList([]*kubevirtv1.VirtualMachine{newVM("a", "b"), newVM("c", "d")}))
}
