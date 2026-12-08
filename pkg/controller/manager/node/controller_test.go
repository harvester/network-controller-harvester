package node

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

func parseMatchedNodes(t *testing.T, annotation string) []string {
	var nodes []string
	require.NoError(t, json.Unmarshal([]byte(annotation), &nodes))
	return nodes
}

func TestUpdateHostNetworkConfigMatchedNodeAnnotation(t *testing.T) {
	node1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1",
			Labels: map[string]string{
				"kubernetes.io/hostname": "node1",
				"env":                    "prod",
			},
		},
	}

	tests := []struct {
		name              string
		hnc               *networkv1.HostNetworkConfig
		node              *corev1.Node
		expectUpdate      bool
		expectMatchedNode []string
	}{
		{
			name: "node matches selector and adds to empty annotation",
			hnc: &networkv1.HostNetworkConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "hnc-1",
				},
				Spec: networkv1.HostNetworkConfigSpec{
					NodeSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"env": "prod"},
					},
				},
			},
			node:              node1,
			expectUpdate:      true,
			expectMatchedNode: []string{"node1"},
		},
		{
			name: "node matches selector and appends to existing matched nodes",
			hnc: &networkv1.HostNetworkConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "hnc-2",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node2"]`,
					},
				},
				Spec: networkv1.HostNetworkConfigSpec{
					NodeSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"env": "prod"},
					},
				},
			},
			node:              node1,
			expectUpdate:      true,
			expectMatchedNode: []string{"node1", "node2"},
		},
		{
			name: "node already in matched-nodes, no update triggered",
			hnc: &networkv1.HostNetworkConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "hnc-3",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node1"]`,
					},
				},
				Spec: networkv1.HostNetworkConfigSpec{
					NodeSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"env": "prod"},
					},
				},
			},
			node:         node1,
			expectUpdate: false,
		},
		{
			name: "node does not match selector and is removed from existing matched nodes",
			hnc: &networkv1.HostNetworkConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "hnc-4",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node1","node2"]`,
					},
				},
				Spec: networkv1.HostNetworkConfigSpec{
					NodeSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"env": "staging"},
					},
				},
			},
			node:              node1,
			expectUpdate:      true,
			expectMatchedNode: []string{"node2"},
		},
		{
			name: "node does not match selector and was not in matched-nodes, no update",
			hnc: &networkv1.HostNetworkConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "hnc-5",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node2"]`,
					},
				},
				Spec: networkv1.HostNetworkConfigSpec{
					NodeSelector: &metav1.LabelSelector{
						MatchLabels: map[string]string{"env": "staging"},
					},
				},
			},
			node:         node1,
			expectUpdate: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nchclientset := fake.NewSimpleClientset(tc.hnc)
			nchclientset.ClearActions()

			h := Handler{
				hostNetworkConfigClient: fakeclients.HostNetworkConfigClient(nchclientset.NetworkV1beta1().HostNetworkConfigs),
			}

			err := h.updateHostNetworkConfigMatchedNodeAnnotation(tc.hnc, tc.node)
			require.NoError(t, err)

			if !tc.expectUpdate {
				assert.Empty(t, nchclientset.Actions())
			} else {
				require.NotEmpty(t, nchclientset.Actions())
				updatedHnc, err := nchclientset.NetworkV1beta1().HostNetworkConfigs().Get(context.TODO(), tc.hnc.Name, metav1.GetOptions{})
				require.NoError(t, err)
				annotation := updatedHnc.Annotations[utils.KeyMatchedNodes]
				assert.Equal(t, tc.expectMatchedNode, parseMatchedNodes(t, annotation))
			}
		})
	}
}

func TestUpdateMatchedNodeAnnotation(t *testing.T) {
	node1 := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "node1",
			Labels: map[string]string{
				"network": "custom",
			},
		},
	}

	tests := []struct {
		name              string
		vc                *networkv1.VlanConfig
		node              *corev1.Node
		expectUpdate      bool
		expectMatchedNode []string
	}{
		{
			name: "node matches VlanConfig selector and updates annotation",
			vc: &networkv1.VlanConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vc-1",
				},
				Spec: networkv1.VlanConfigSpec{
					NodeSelector: map[string]string{"network": "custom"},
				},
			},
			node:              node1,
			expectUpdate:      true,
			expectMatchedNode: []string{"node1"},
		},
		{
			name: "node already in VlanConfig annotation, no update",
			vc: &networkv1.VlanConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vc-2",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node1"]`,
					},
				},
				Spec: networkv1.VlanConfigSpec{
					NodeSelector: map[string]string{"network": "custom"},
				},
			},
			node:         node1,
			expectUpdate: false,
		},
		{
			name: "node no longer matches VlanConfig selector, node removed",
			vc: &networkv1.VlanConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "vc-3",
					Annotations: map[string]string{
						utils.KeyMatchedNodes: `["node1","node2"]`,
					},
				},
				Spec: networkv1.VlanConfigSpec{
					NodeSelector: map[string]string{"network": "other"},
				},
			},
			node:              node1,
			expectUpdate:      true,
			expectMatchedNode: []string{"node2"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			nchclientset := fake.NewSimpleClientset(tc.vc)
			nchclientset.ClearActions()

			h := Handler{
				vcClient: fakeclients.VlanConfigClient(nchclientset.NetworkV1beta1().VlanConfigs),
			}

			err := h.updateMatchedNodeAnnotation(tc.vc, tc.node)
			require.NoError(t, err)

			if !tc.expectUpdate {
				assert.Empty(t, nchclientset.Actions())
			} else {
				require.NotEmpty(t, nchclientset.Actions())
				updatedVc, err := nchclientset.NetworkV1beta1().VlanConfigs().Get(context.TODO(), tc.vc.Name, metav1.GetOptions{})
				require.NoError(t, err)
				annotation := updatedVc.Annotations[utils.KeyMatchedNodes]
				assert.Equal(t, tc.expectMatchedNode, parseMatchedNodes(t, annotation))
			}
		})
	}
}

func TestRemoveNodeFromOneVlanConfig(t *testing.T) {
	t.Run("empty annotation does nothing", func(t *testing.T) {
		h := Handler{}
		vc := &networkv1.VlanConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vc-1",
			},
		}
		err := h.removeNodeFromOneVlanConfig(vc, "node1")
		assert.NoError(t, err)
	})

	t.Run("node not in annotation does not update", func(t *testing.T) {
		vc := &networkv1.VlanConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vc-2",
				Annotations: map[string]string{
					utils.KeyMatchedNodes: `["node2"]`,
				},
			},
		}

		nchclientset := fake.NewSimpleClientset(vc)
		nchclientset.ClearActions()

		h := Handler{
			vcClient: fakeclients.VlanConfigClient(nchclientset.NetworkV1beta1().VlanConfigs),
		}

		err := h.removeNodeFromOneVlanConfig(vc, "node1")
		assert.NoError(t, err)
		assert.Empty(t, nchclientset.Actions())
	})

	t.Run("node in annotation is removed and deletes related vlanstatus", func(t *testing.T) {
		vs := &networkv1.VlanStatus{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vs-node1",
				Labels: map[string]string{
					utils.KeyVlanConfigLabel: "vc-3",
					utils.KeyNodeLabel:       "node1",
				},
			},
		}

		vc := &networkv1.VlanConfig{
			ObjectMeta: metav1.ObjectMeta{
				Name: "vc-3",
				Annotations: map[string]string{
					utils.KeyMatchedNodes: `["node1","node2"]`,
				},
			},
		}

		nchclientset := fake.NewSimpleClientset(vc, vs)
		nchclientset.ClearActions()

		h := Handler{
			vcClient: fakeclients.VlanConfigClient(nchclientset.NetworkV1beta1().VlanConfigs),
			vsClient: fakeclients.VlanStatusClient(nchclientset.NetworkV1beta1().VlanStatuses),
			vsCache:  fakeclients.VlanStatusCache(nchclientset.NetworkV1beta1().VlanStatuses),
		}

		err := h.removeNodeFromOneVlanConfig(vc, "node1")
		assert.NoError(t, err)

		updatedVc, err := nchclientset.NetworkV1beta1().VlanConfigs().Get(context.TODO(), vc.Name, metav1.GetOptions{})
		require.NoError(t, err)
		assert.Equal(t, []string{"node2"}, parseMatchedNodes(t, updatedVc.Annotations[utils.KeyMatchedNodes]))

		// verify vs-node1 was deleted
		_, err = nchclientset.NetworkV1beta1().VlanStatuses().Get(context.TODO(), "vs-node1", metav1.GetOptions{})
		assert.True(t, apierrors.IsNotFound(err))
	})
}
