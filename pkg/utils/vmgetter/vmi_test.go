package vmgetter

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	kubevirtv1 "kubevirt.io/api/core/v1"

	ctlkubevirtv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/kubevirt.io/v1"
	nadv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
)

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

func TestVmiGetterWithK8sSets(t *testing.T) {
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

	// 1. Filter for node1 only
	node1Set := sets.New[string]("node1")
	vmis, err := getter.WhoUseNad(nad, true, node1Set)
	assert.NoError(t, err)
	assert.Len(t, vmis, 1)
	assert.Equal(t, "node1", vmis[0].Status.NodeName)

	names, err := getter.VmiNamesWhoUseNad(nad, true, node1Set)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vmi1"}, names)

	// 2. Filter for node2 only
	node2Set := sets.New[string]("node2")
	vmis, err = getter.WhoUseNad(nad, true, node2Set)
	assert.NoError(t, err)
	assert.Len(t, vmis, 1)
	assert.Equal(t, "node2", vmis[0].Status.NodeName)

	names, err = getter.VmiNamesWhoUseNad(nad, true, node2Set)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vmi2"}, names)

	// 3. Filter with both nodes
	bothNodes := sets.New[string]("node1", "node2")
	vmis, err = getter.WhoUseNad(nad, true, bothNodes)
	assert.NoError(t, err)
	assert.Len(t, vmis, 2)

	// 4. Test deduplication across multiple NADs
	names, err = getter.VmiNamesWhoUseNads([]*nadv1.NetworkAttachmentDefinition{nad, nad}, true, bothNodes)
	assert.NoError(t, err)
	assert.Equal(t, []string{"default/vmi1", "default/vmi2"}, names)

	// 5. No filter
	vmis, err = getter.WhoUseNad(nad, false, nil)
	assert.NoError(t, err)
	assert.Len(t, vmis, 2)
}
