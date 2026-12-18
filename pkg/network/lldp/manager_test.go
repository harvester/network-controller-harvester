package lldp

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeConn struct {
	frames chan []byte
	mu     sync.Mutex
	sent   [][]byte
}

func (f *fakeConn) Read() ([]byte, error) {
	select {
	case b := <-f.frames:
		return b, nil
	case <-time.After(10 * time.Millisecond):
		return nil, nil
	}
}

func (f *fakeConn) Write(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, b)
	return nil
}

func (f *fakeConn) Close() error { return nil }

func TestManagerLearnsAndExpiresNeighbors(t *testing.T) {
	conn := &fakeConn{frames: make(chan []byte, 4)}
	changes := make(chan []string, 10)
	m := NewManager(func(int) (Conn, error) { return conn, nil }, nil, func(_ string, owners []string) {
		changes <- owners
	})
	now := time.Now()
	m.now = func() time.Time { return now }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go m.Start(ctx)
	require.Eventually(t, func() bool { m.mu.Lock(); defer m.mu.Unlock(); return m.ctx != nil }, time.Second, 5*time.Millisecond)

	m.Set("nic", map[string]Target{"eno1": {Index: 2}})
	conn.frames <- loadFrame(t, "mikrotik-lldp")
	conn.frames <- loadFrame(t, "mikrotik-cdp")

	assert.Equal(t, []string{"nic"}, <-changes)
	assert.Equal(t, []string{"nic"}, <-changes)
	ns := m.Neighbors("eno1")
	require.Len(t, ns, 2)
	assert.Equal(t, "cdp", ns[0].Protocol)
	assert.Equal(t, "lldp", ns[1].Protocol)

	// The same frame again is a refresh, not a change.
	conn.frames <- loadFrame(t, "mikrotik-lldp")
	select {
	case <-changes:
		t.Fatal("refresh must not report a change")
	case <-time.After(100 * time.Millisecond):
	}

	// After the TTL the neighbors expire.
	now = now.Add(3 * time.Minute)
	m.expire()
	assert.Equal(t, []string{"nic"}, <-changes)
	assert.Empty(t, m.Neighbors("eno1"))

	m.Set("nic", nil)
	assert.Nil(t, m.Neighbors("eno1"))
}
