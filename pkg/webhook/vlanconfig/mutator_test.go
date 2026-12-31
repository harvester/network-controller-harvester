package vlanconfig

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/harvester/webhook/pkg/server/admission"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

func newNode(name string, lbs map[string]string) *corev1.Node {
	return &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name, Labels: lbs}}
}

func newMutator(t *testing.T, nodes ...*corev1.Node) *Mutator {
	t.Helper()
	cs := fake.NewSimpleClientset()
	for _, n := range nodes {
		_, err := cs.CoreV1().Nodes().Create(context.TODO(), n, metav1.CreateOptions{})
		require.NoError(t, err)
	}
	return NewVlanConfigMutator(fakeclients.NodeCache(cs.CoreV1().Nodes))
}

func newVC(cn string, lbs, nodeSelector map[string]string) *networkv1.VlanConfig {
	return &networkv1.VlanConfig{
		ObjectMeta: metav1.ObjectMeta{Name: "vc1", Labels: lbs},
		Spec:       networkv1.VlanConfigSpec{ClusterNetwork: cn, Uplink: networkv1.Uplink{}, NodeSelector: nodeSelector},
	}
}

func patchPaths(p admission.Patch) []string {
	paths := make([]string, 0, len(p))
	for _, op := range p {
		paths = append(paths, op.Path)
	}
	return paths
}

func matchedNodesOf(t *testing.T, p admission.Patch) []string {
	for _, op := range p {
		if op.Path != "/metadata/annotations" {
			continue
		}
		var nodes []string
		raw := op.Value.(map[string]string)[utils.KeyMatchedNodes]
		assert.NoError(t, json.Unmarshal([]byte(raw), &nodes))
		return nodes
	}
	return nil
}

func TestMutatorCreate(t *testing.T) {
	m := newMutator(t,
		newNode("n1", map[string]string{"zone": "a"}),
		newNode("n2", map[string]string{"zone": "b"}),
		newNode("witness", map[string]string{utils.HarvesterWitnessNodeLabelKey: utils.ValueTrue}),
	)

	t.Run("mgmt cluster network is skipped", func(t *testing.T) {
		p, err := m.Create(nil, newVC(utils.ManagementClusterNetworkName, nil, nil))
		assert.NoError(t, err)
		assert.Nil(t, p)
	})

	t.Run("label and matched nodes, witness excluded", func(t *testing.T) {
		p, err := m.Create(nil, newVC("cn1", nil, nil))
		assert.NoError(t, err)
		assert.Equal(t, []string{"/metadata/labels", "/metadata/annotations"}, patchPaths(p))
		assert.ElementsMatch(t, []string{"n1", "n2"}, matchedNodesOf(t, p))
		assert.Equal(t, "cn1", p[0].Value.(map[string]string)[utils.KeyClusterNetworkLabel])
	})

	t.Run("node selector is honored", func(t *testing.T) {
		p, err := m.Create(nil, newVC("cn1", nil, map[string]string{"zone": "a"}))
		assert.NoError(t, err)
		assert.Equal(t, []string{"n1"}, matchedNodesOf(t, p))
	})

	t.Run("label already correct and no node matches yields no patch", func(t *testing.T) {
		vc := newVC("cn1", map[string]string{utils.KeyClusterNetworkLabel: "cn1"}, map[string]string{"zone": "none"})
		p, err := m.Create(nil, vc)
		assert.NoError(t, err)
		assert.Empty(t, p)
	})
}

func TestMutatorUpdate(t *testing.T) {
	m := newMutator(t, newNode("n1", nil))
	lbl := map[string]string{utils.KeyClusterNetworkLabel: "cn1"}

	t.Run("deleting object is ignored", func(t *testing.T) {
		now := metav1.Now()
		nv := newVC("cn1", nil, nil)
		nv.DeletionTimestamp = &now
		p, err := m.Update(nil, newVC("cn1", nil, nil), nv)
		assert.NoError(t, err)
		assert.Nil(t, p)
	})

	t.Run("mgmt cluster network is skipped", func(t *testing.T) {
		p, err := m.Update(nil, newVC("mgmt", nil, nil), newVC("mgmt", nil, nil))
		assert.NoError(t, err)
		assert.Nil(t, p)
	})

	t.Run("unchanged cluster network only refreshes matched nodes", func(t *testing.T) {
		p, err := m.Update(nil, newVC("cn1", lbl, nil), newVC("cn1", lbl, nil))
		assert.NoError(t, err)
		assert.Equal(t, []string{"/metadata/annotations"}, patchPaths(p))
		assert.Equal(t, []string{"n1"}, matchedNodesOf(t, p))
	})

	t.Run("changed cluster network also patches label", func(t *testing.T) {
		p, err := m.Update(nil, newVC("cn1", lbl, nil), newVC("cn2", lbl, nil))
		assert.NoError(t, err)
		assert.Equal(t, []string{"/metadata/labels", "/metadata/annotations"}, patchPaths(p))
		assert.Equal(t, "cn2", p[0].Value.(map[string]string)[utils.KeyClusterNetworkLabel])
	})
}

func TestGetCnLabelPatch(t *testing.T) {
	assert.Nil(t, getCnLabelPatch(newVC("cn1", map[string]string{utils.KeyClusterNetworkLabel: "cn1"}, nil)))

	p := getCnLabelPatch(newVC("cn1", map[string]string{"keep": "me", utils.KeyClusterNetworkLabel: "old"}, nil))
	assert.Len(t, p, 1)
	assert.Equal(t, admission.PatchOpReplace, p[0].Op)
	lbs := p[0].Value.(map[string]string)
	assert.Equal(t, "cn1", lbs[utils.KeyClusterNetworkLabel])
	assert.Equal(t, "me", lbs["keep"])
}

func TestMatchedNodesToPatch(t *testing.T) {
	vc := newVC("cn1", nil, nil)
	vc.Annotations = map[string]string{"keep": "me"}
	p, err := matchedNodesToPatch(vc, []string{"a", "b"})
	assert.NoError(t, err)
	anns := p[0].Value.(map[string]string)
	assert.Equal(t, "me", anns["keep"])
	assert.Equal(t, `["a","b"]`, anns[utils.KeyMatchedNodes])
}

func TestMutatorResource(t *testing.T) {
	r := newMutator(t).Resource()
	assert.Equal(t, []string{"vlanconfigs"}, r.Names)
	assert.Equal(t, networkv1.SchemeGroupVersion.Group, r.APIGroup)
	assert.Len(t, r.OperationTypes, 2)
}
