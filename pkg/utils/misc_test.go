package utils

import (
	"strings"
	"testing"

	"github.com/harvester/webhook/pkg/config"
	"github.com/harvester/webhook/pkg/server/admission"
	"github.com/rancher/wrangler/v3/pkg/webhook"
	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	admissionv1 "k8s.io/api/admission/v1"
	authenticationv1 "k8s.io/api/authentication/v1"
)

func TestName(t *testing.T) {
	n := Name("pre-", "a", "b")
	assert.True(t, strings.HasPrefix(n, "pre-a-b-"))
	assert.Len(t, n, len("pre-a-b-")+8)
	assert.Equal(t, n, Name("pre-", "a", "b"), "deterministic")
	assert.NotEqual(t, n, Name("pre-", "a", "c"))

	long := Name(strings.Repeat("x", 100))
	assert.LessOrEqual(t, len(long), maxLengthOfName)
	assert.NotEqual(t, Name(strings.Repeat("x", 100)+"1"), Name(strings.Repeat("x", 100)+"2"),
		"checksum is computed before truncation")
}

func TestNewSelector(t *testing.T) {
	s, err := NewSelector(nil)
	assert.NoError(t, err)
	assert.True(t, s.Empty())

	s, err = NewSelector(map[string]string{"a": "1", "b": "2"})
	assert.NoError(t, err)
	assert.True(t, s.Matches(labelSet{"a": "1", "b": "2", "c": "3"}))
	assert.False(t, s.Matches(labelSet{"a": "1"}))

	_, err = NewSelector(map[string]string{"bad key!": "1"})
	assert.Error(t, err)
}

type labelSet map[string]string

func (l labelSet) Has(k string) bool   { _, ok := l[k]; return ok }
func (l labelSet) Get(k string) string { return l[k] }
func (l labelSet) Lookup(k string) (string, bool) {
	v, ok := l[k]
	return v, ok
}

func TestIsReservedSubnet(t *testing.T) {
	tests := []struct {
		subnet, provider string
		reserved         bool
		wantErr          bool
	}{
		{"join", ovnProvider, true, false},
		{"ovn-default", ovnProvider, true, false},
		{"join", "other.ns.provider", true, true},
		{"ovn-default", "", true, true},
		{"my-subnet", ovnProvider, false, false},
		{"my-subnet", "other", false, false},
	}
	for _, tc := range tests {
		got, err := IsReservedSubnet(tc.subnet, tc.provider)
		assert.Equal(t, tc.reserved, got, "%s/%s", tc.subnet, tc.provider)
		assert.Equal(t, tc.wantErr, err != nil, "%s/%s", tc.subnet, tc.provider)
	}
}

func TestMgmtHelpers(t *testing.T) {
	assert.True(t, IsManagementClusterNetwork("mgmt"))
	assert.False(t, IsManagementClusterNetwork("cn1"))
	assert.Equal(t, "mgmt-vlanconfig-node1", GetMgmtVlanConfigName("node1"))
}

func TestIsUserRequestForMgmtCluster(t *testing.T) {
	const controller = "system:serviceaccount:harvester-system:ctrl"
	newReq := func(user string) *admission.Request {
		wr := &webhook.Request{AdmissionRequest: admissionv1.AdmissionRequest{
			UserInfo: authenticationv1.UserInfo{Username: user}}}
		return admission.NewRequest(wr, &config.Options{ControllerUsername: controller})
	}

	assert.True(t, IsUserRequestForMgmtCluster(newReq("admin"), "mgmt"))
	assert.False(t, IsUserRequestForMgmtCluster(newReq(controller), "mgmt"))
	assert.False(t, IsUserRequestForMgmtCluster(newReq("admin"), "cn1"))
	assert.False(t, IsUserRequestForMgmtCluster(nil, "mgmt"))
}

func TestLogLevel(t *testing.T) {
	orig := logrus.GetLevel()
	defer logrus.SetLevel(orig)

	SetLogLevel("debug")
	assert.Equal(t, "debug", GetLogLevel())
	assert.False(t, IsDefaultLogLevel())

	SetLogLevel("not-a-level")
	assert.Equal(t, GetDefaultLogLevel(), GetLogLevel(), "falls back to info")
	assert.True(t, IsDefaultLogLevel())
}
