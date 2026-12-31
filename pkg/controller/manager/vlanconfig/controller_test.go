package vlanconfig

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"

	networkv1 "github.com/harvester/harvester-network-controller/pkg/apis/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/generated/clientset/versioned/fake"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/fakeclients"
)

// failingCNClient makes every write of the cluster network client fail.
type failingCNClient struct {
	fakeclients.ClusterNetworkClient
}

func (failingCNClient) Create(*networkv1.ClusterNetwork) (*networkv1.ClusterNetwork, error) {
	return nil, errors.New("create failed")
}

func (failingCNClient) Update(*networkv1.ClusterNetwork) (*networkv1.ClusterNetwork, error) {
	return nil, errors.New("update failed")
}

// nilOnErrCNCache mimics the real wrangler cache, which returns a nil object together with the
// error. The generated fake clientset returns an empty, non-nil object with a NotFound error,
// and the handler relies on the nil object to tell that the cluster network does not exist.
type nilOnErrCNCache struct {
	fakeclients.ClusterNetworkCache
}

func (c nilOnErrCNCache) Get(name string) (*networkv1.ClusterNetwork, error) {
	cn, err := c.ClusterNetworkCache.Get(name)
	if err != nil {
		return nil, err
	}
	return cn, nil
}

func newHandler(cs *fake.Clientset) Handler {
	return Handler{
		cnClient: fakeclients.ClusterNetworkClient(cs.NetworkV1beta1().ClusterNetworks),
		cnCache:  nilOnErrCNCache{fakeclients.ClusterNetworkCache(cs.NetworkV1beta1().ClusterNetworks)},
		vsCache:  fakeclients.VlanStatusCache(cs.NetworkV1beta1().VlanStatuses),
		vcCache:  fakeclients.VlanConfigCache(cs.NetworkV1beta1().VlanConfigs),
		vcClient: fakeclients.VlanConfigClient(cs.NetworkV1beta1().VlanConfigs),
	}
}

func newVC(name, cn string, mtu int, deleting bool) *networkv1.VlanConfig {
	vc := &networkv1.VlanConfig{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{utils.KeyClusterNetworkLabel: cn},
		},
		Spec: networkv1.VlanConfigSpec{ClusterNetwork: cn},
	}
	if mtu != 0 {
		vc.Spec.Uplink.LinkAttrs = &networkv1.LinkAttrs{MTU: mtu}
	}
	if deleting {
		now := metav1.Now()
		vc.DeletionTimestamp = &now
	}
	return vc
}

func newCN(name string, ready bool, annotations map[string]string) *networkv1.ClusterNetwork {
	cn := &networkv1.ClusterNetwork{ObjectMeta: metav1.ObjectMeta{Name: name, Annotations: annotations}}
	if ready {
		networkv1.Ready.True(&cn.Status)
	} else {
		networkv1.Ready.False(&cn.Status)
	}
	return cn
}

func newVS(name, cn string) *networkv1.VlanStatus {
	return &networkv1.VlanStatus{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{utils.KeyClusterNetworkLabel: cn},
		},
		Status: networkv1.VlStatus{ClusterNetwork: cn},
	}
}

func getCN(t *testing.T, cs *fake.Clientset, name string) *networkv1.ClusterNetwork {
	cn, err := cs.NetworkV1beta1().ClusterNetworks().Get(context.TODO(), name, metav1.GetOptions{})
	require.NoError(t, err)
	return cn
}

func TestEnsureClusterNetworkIgnoredInputs(t *testing.T) {
	h := newHandler(fake.NewSimpleClientset())

	for name, vc := range map[string]*networkv1.VlanConfig{
		"nil":      nil,
		"mgmt":     newVC("vc", utils.ManagementClusterNetworkName, 0, false),
		"deleting": newVC("vc", "cn1", 0, true),
	} {
		got, err := h.EnsureClusterNetwork("", vc)
		assert.NoError(t, err, name)
		assert.Nil(t, got, name)
	}
}

func TestEnsureClusterNetworkCreate(t *testing.T) {
	tests := []struct {
		name    string
		mtu     int
		wantMTU string
	}{
		{"no MTU defaults to 1500", 0, "1500"},
		{"configured MTU", 9000, "9000"},
		{"invalid MTU falls back to the default", 100, "1500"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset()
			vc := newVC("vc1", "cn1", tc.mtu, false)
			got, err := newHandler(cs).EnsureClusterNetwork("", vc)
			require.NoError(t, err)
			assert.Same(t, vc, got)

			cn := getCN(t, cs, "cn1")
			assert.Equal(t, tc.wantMTU, cn.Annotations[utils.KeyUplinkMTU])
			assert.Equal(t, "vc1", cn.Annotations[utils.KeyMTUSourceVlanConfig])
		})
	}
}

func TestEnsureClusterNetworkExisting(t *testing.T) {
	t.Run("same MTU is not updated, source annotation kept", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, map[string]string{
			utils.KeyUplinkMTU: "9000", utils.KeyMTUSourceVlanConfig: "first",
		}))
		_, err := newHandler(cs).EnsureClusterNetwork("", newVC("second", "cn1", 9000, false))
		require.NoError(t, err)
		assert.Equal(t, "first", getCN(t, cs, "cn1").Annotations[utils.KeyMTUSourceVlanConfig])
	})

	t.Run("changed MTU updates both annotations", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, map[string]string{
			utils.KeyUplinkMTU: "1500", utils.KeyMTUSourceVlanConfig: "first",
		}))
		_, err := newHandler(cs).EnsureClusterNetwork("", newVC("second", "cn1", 9000, false))
		require.NoError(t, err)
		cn := getCN(t, cs, "cn1")
		assert.Equal(t, "9000", cn.Annotations[utils.KeyUplinkMTU])
		assert.Equal(t, "second", cn.Annotations[utils.KeyMTUSourceVlanConfig])
	})

	t.Run("cluster network without annotations gets them", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil))
		_, err := newHandler(cs).EnsureClusterNetwork("", newVC("vc1", "cn1", 0, false))
		require.NoError(t, err)
		cn := getCN(t, cs, "cn1")
		assert.Equal(t, "1500", cn.Annotations[utils.KeyUplinkMTU])
		assert.Equal(t, "vc1", cn.Annotations[utils.KeyMTUSourceVlanConfig])
	})
}

func TestEnsureClusterNetworkErrors(t *testing.T) {
	t.Run("create error", func(t *testing.T) {
		cs := fake.NewSimpleClientset()
		h := newHandler(cs)
		h.cnClient = failingCNClient{}
		got, err := h.EnsureClusterNetwork("", newVC("vc1", "cn1", 0, false))
		assert.Error(t, err)
		assert.Nil(t, got)
	})

	t.Run("update error", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, map[string]string{utils.KeyUplinkMTU: "1500"}))
		h := newHandler(cs)
		h.cnClient = failingCNClient{}
		got, err := h.EnsureClusterNetwork("", newVC("vc1", "cn1", 9000, false))
		assert.ErrorContains(t, err, "update failed")
		assert.Nil(t, got)
	})
}

func TestSetClusterNetworkReady(t *testing.T) {
	t.Run("ignored inputs", func(t *testing.T) {
		h := newHandler(fake.NewSimpleClientset())
		now := metav1.Now()
		deleting := newVS("vs", "cn1")
		deleting.DeletionTimestamp = &now
		for name, vs := range map[string]*networkv1.VlanStatus{
			"nil":      nil,
			"mgmt":     newVS("vs", utils.ManagementClusterNetworkName),
			"deleting": deleting,
		} {
			got, err := h.SetClusterNetworkReady("", vs)
			assert.NoError(t, err, name)
			assert.Nil(t, got, name)
		}
	})

	t.Run("unready cluster network becomes ready", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", false, nil))
		vs := newVS("vs", "cn1")
		got, err := newHandler(cs).SetClusterNetworkReady("", vs)
		require.NoError(t, err)
		assert.Same(t, vs, got)
		assert.True(t, networkv1.Ready.IsTrue(getCN(t, cs, "cn1").Status))
	})

	t.Run("already ready is kept", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil))
		_, err := newHandler(cs).SetClusterNetworkReady("", newVS("vs", "cn1"))
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsTrue(getCN(t, cs, "cn1").Status))
	})

	t.Run("missing cluster network is an error", func(t *testing.T) {
		got, err := newHandler(fake.NewSimpleClientset()).SetClusterNetworkReady("", newVS("vs", "cn1"))
		assert.ErrorContains(t, err, "set cluster network of vs vs ready failed")
		assert.Nil(t, got)
	})

	t.Run("update error", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", false, nil))
		h := newHandler(cs)
		h.cnClient = failingCNClient{}
		_, err := h.SetClusterNetworkReady("", newVS("vs", "cn1"))
		assert.Error(t, err)
	})
}

func TestSetClusterNetworkUnready(t *testing.T) {
	t.Run("ignored inputs", func(t *testing.T) {
		h := newHandler(fake.NewSimpleClientset())
		for name, vs := range map[string]*networkv1.VlanStatus{
			"nil":  nil,
			"mgmt": newVS("vs", utils.ManagementClusterNetworkName),
		} {
			got, err := h.SetClusterNetworkUnready("", vs)
			assert.NoError(t, err, name)
			assert.Nil(t, got, name)
		}
	})

	t.Run("other vlanstatuses remain, cluster network stays ready", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil), newVS("vs1", "cn1"), newVS("vs2", "cn1"))
		got, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		require.NoError(t, err)
		assert.NotNil(t, got)
		assert.True(t, networkv1.Ready.IsTrue(getCN(t, cs, "cn1").Status))
	})

	t.Run("last vlanstatus makes the cluster network unready", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil), newVS("vs1", "cn1"))
		_, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsFalse(getCN(t, cs, "cn1").Status))
	})

	t.Run("vlanstatus already gone from the cache also makes it unready", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil))
		_, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsFalse(getCN(t, cs, "cn1").Status))
	})

	t.Run("the only remaining vlanstatus is a different one", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, nil), newVS("vs2", "cn1"))
		got, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		assert.ErrorContains(t, err, "the only remain vlanstatus vs2 is not vs1")
		assert.Nil(t, got)
		assert.True(t, networkv1.Ready.IsTrue(getCN(t, cs, "cn1").Status))
	})

	t.Run("already unready is kept", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", false, nil), newVS("vs1", "cn1"))
		_, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		require.NoError(t, err)
		assert.True(t, networkv1.Ready.IsFalse(getCN(t, cs, "cn1").Status))
	})

	t.Run("missing cluster network is an error", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newVS("vs1", "cn1"))
		got, err := newHandler(cs).SetClusterNetworkUnready("", newVS("vs1", "cn1"))
		assert.ErrorContains(t, err, "set cluster network unready before deleting vs vs1 failed")
		assert.Nil(t, got)
	})
}

func TestOnVlanConfigRemove(t *testing.T) {
	source := map[string]string{utils.KeyUplinkMTU: "9000", utils.KeyMTUSourceVlanConfig: "vc1"}

	tests := []struct {
		name       string
		vc         *networkv1.VlanConfig
		objects    []runtime.Object
		wantMTU    string // expected uplink-mtu annotation, "" means absent
		wantSource string // expected mtu-source annotation, "" means absent
	}{
		{
			name:       "removed vlanconfig is not the MTU source",
			vc:         newVC("vc2", "cn1", 9000, false),
			objects:    []runtime.Object{newCN("cn1", true, source), newVC("vc3", "cn1", 1600, false)},
			wantMTU:    "9000",
			wantSource: "vc1",
		},
		{
			name:       "switches to a remaining vlanconfig",
			vc:         newVC("vc1", "cn1", 9000, false),
			objects:    []runtime.Object{newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false), newVC("vc2", "cn1", 9000, false)},
			wantMTU:    "9000",
			wantSource: "vc2",
		},
		{
			name: "prefers a non-zero MTU candidate over a zero MTU one",
			vc:   newVC("vc1", "cn1", 9000, false),
			objects: []runtime.Object{
				newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false),
				newVC("a-zero", "cn1", 0, false), newVC("b-nonzero", "cn1", 1600, false),
			},
			wantMTU:    "1600",
			wantSource: "b-nonzero",
		},
		{
			name: "falls back to a zero MTU candidate, which means the default MTU",
			vc:   newVC("vc1", "cn1", 9000, false),
			objects: []runtime.Object{
				newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false), newVC("zero", "cn1", 0, false),
			},
			wantMTU:    "1500",
			wantSource: "zero",
		},
		{
			name: "deleting and invalid MTU candidates are skipped, so annotations are cleared",
			vc:   newVC("vc1", "cn1", 9000, false),
			objects: []runtime.Object{
				newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false),
				newVC("deleting", "cn1", 9000, true), newVC("invalid", "cn1", 100, false),
			},
		},
		{
			name: "vlanconfigs of other cluster networks are not candidates",
			vc:   newVC("vc1", "cn1", 9000, false),
			objects: []runtime.Object{
				newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false), newVC("other", "cn2", 9000, false),
			},
		},
		{
			name:    "no remaining vlanconfig clears the annotations",
			vc:      newVC("vc1", "cn1", 9000, false),
			objects: []runtime.Object{newCN("cn1", true, source), newVC("vc1", "cn1", 9000, false)},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := fake.NewSimpleClientset(tc.objects...)
			got, err := newHandler(cs).OnVlanConfigRemove("", tc.vc)
			require.NoError(t, err)
			assert.Nil(t, got)

			cn := getCN(t, cs, "cn1")
			assert.Equal(t, tc.wantMTU, cn.Annotations[utils.KeyUplinkMTU])
			assert.Equal(t, tc.wantSource, cn.Annotations[utils.KeyMTUSourceVlanConfig])
		})
	}
}

func TestOnVlanConfigRemoveIgnoredAndErrors(t *testing.T) {
	t.Run("ignored inputs", func(t *testing.T) {
		h := newHandler(fake.NewSimpleClientset())
		got, err := h.OnVlanConfigRemove("", nil)
		assert.NoError(t, err)
		assert.Nil(t, got)

		got, err = h.OnVlanConfigRemove("", newVC("vc", utils.ManagementClusterNetworkName, 0, false))
		assert.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("missing cluster network is not an error", func(t *testing.T) {
		got, err := newHandler(fake.NewSimpleClientset()).OnVlanConfigRemove("", newVC("vc1", "cn1", 0, false))
		assert.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("update error when switching the source", func(t *testing.T) {
		cs := fake.NewSimpleClientset(
			newCN("cn1", true, map[string]string{utils.KeyMTUSourceVlanConfig: "vc1"}), newVC("vc2", "cn1", 9000, false))
		h := newHandler(cs)
		h.cnClient = failingCNClient{}
		_, err := h.OnVlanConfigRemove("", newVC("vc1", "cn1", 9000, false))
		assert.ErrorContains(t, err, "failed to update cluster network cn1")
	})

	t.Run("update error when clearing the annotations", func(t *testing.T) {
		cs := fake.NewSimpleClientset(newCN("cn1", true, map[string]string{utils.KeyMTUSourceVlanConfig: "vc1"}))
		h := newHandler(cs)
		h.cnClient = failingCNClient{}
		_, err := h.OnVlanConfigRemove("", newVC("vc1", "cn1", 9000, false))
		assert.ErrorContains(t, err, "failed to clear cluster network cn1")
	})
}
