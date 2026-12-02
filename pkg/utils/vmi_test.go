package utils

import (
	"testing"

	mapset "github.com/deckarep/golang-set/v3"
	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"

	ctlkubevirtv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/kubevirt.io/v1"
)

// mockV2Set mimics github.com/deckarep/golang-set/v2.Set[string]
type mockV2Set struct {
	elements map[string]struct{}
}

func newMockV2Set(elems ...string) *mockV2Set {
	s := &mockV2Set{elements: make(map[string]struct{})}
	for _, e := range elems {
		s.elements[e] = struct{}{}
	}
	return s
}

func (s *mockV2Set) Cardinality() int {
	return len(s.elements)
}

func (s *mockV2Set) Contains(val ...string) bool {
	for _, v := range val {
		if _, ok := s.elements[v]; !ok {
			return false
		}
	}
	return true
}

type mockVmiCache struct {
	ctlkubevirtv1.VirtualMachineInstanceCache
	vmis []*kubevirtv1.VirtualMachineInstance
}

func (m *mockVmiCache) GetByIndex(indexName, key string) ([]*kubevirtv1.VirtualMachineInstance, error) {
	if key == "default/test-nad" {
		return m.vmis, nil
	}
	return nil, nil
}

func TestNodeFilterCompatibility(t *testing.T) {
	// Verify that mockV2Set satisfies NodeFilter interface
	var _ NodeFilter = (*mockV2Set)(nil)

	// Verify that golang-set/v3 Set[string] satisfies NodeFilter interface
	var _ NodeFilter = mapset.NewSet[string]()

	vmi1 := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vmi1",
			Namespace: "default",
		},
		Status: kubevirtv1.VirtualMachineInstanceStatus{
			NodeName: "node1",
		},
	}
	vmi2 := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "vmi2",
			Namespace: "default",
		},
		Status: kubevirtv1.VirtualMachineInstanceStatus{
			NodeName: "node2",
		},
	}

	cache := &mockVmiCache{
		vmis: []*kubevirtv1.VirtualMachineInstance{vmi1, vmi2},
	}
	getter := NewVmiGetter(cache)
	assert.NotNil(t, getter)

	nad := &nadv1.NetworkAttachmentDefinition{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-nad",
			Namespace: "default",
		},
	}

	// 1. Test with v3 set filtering for node1 only
	v3Set := mapset.NewSet[string]("node1")
	vmis, err := getter.WhoUseNad(nad, true, v3Set)
	assert.NoError(t, err)
	assert.Len(t, vmis, 1)
	assert.Equal(t, "node1", vmis[0].Status.NodeName)

	names, err := getter.VmiNamesWhoUseNad(nad, true, v3Set)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vmi1"}, names)

	// 2. Test with mock v2 set filtering for node2 only
	v2Set := newMockV2Set("node2")
	vmis, err = getter.WhoUseNad(nad, true, v2Set)
	assert.NoError(t, err)
	assert.Len(t, vmis, 1)
	assert.Equal(t, "node2", vmis[0].Status.NodeName)

	names, err = getter.VmiNamesWhoUseNad(nad, true, v2Set)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vmi2"}, names)

	// 3. Test with no filter (filterFlag = false, nodesFilter = nil)
	vmis, err = getter.WhoUseNad(nad, false, nil)
	assert.NoError(t, err)
	assert.Len(t, vmis, 2)
}
