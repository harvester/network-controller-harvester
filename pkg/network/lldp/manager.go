package lldp

import (
	"context"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

const (
	// TransmitInterval is the LLDP msgTxInterval default from IEEE 802.1AB.
	TransmitInterval = 30 * time.Second
	// TransmitTTL is msgTxInterval x msgTxHold (4).
	TransmitTTL = 4 * TransmitInterval

	expiryInterval = 5 * time.Second
)

// Conn is a packet socket bound to one link.
type Conn interface {
	// Read returns the next LLDP or CDP frame. It returns (nil, nil) when its
	// read deadline expires so that the caller can check for cancellation.
	Read() ([]byte, error)
	Write(frame []byte) error
	Close() error
}

// Dialer opens a Conn on the link with the given index.
type Dialer func(ifIndex int) (Conn, error)

// AdvertisementFunc returns what to send on a link.
type AdvertisementFunc func(ifName string) (*Advertisement, error)

// ChangeFunc is called with the owners of a link whose neighbors changed.
type ChangeFunc func(ifName string, owners []string)

// Target is a link that an owner wants neighbor discovery on.
type Target struct {
	Index    int
	Transmit bool
}

// Manager runs one listener per link and keeps the neighbor table.
type Manager struct {
	dial      Dialer
	advertise AdvertisementFunc
	onChange  ChangeFunc
	now       func() time.Time

	mu     sync.Mutex
	ctx    context.Context
	owners map[string]map[string]Target // owner -> ifName -> target
	links  map[string]*link             // ifName -> link
}

type link struct {
	name      string
	index     int
	transmit  bool
	conn      Conn
	cancel    context.CancelFunc
	neighbors map[string]*entry
}

type entry struct {
	neighbor Neighbor
	expires  time.Time
}

// NewManager creates a manager. Call Start before Set.
func NewManager(dial Dialer, advertise AdvertisementFunc, onChange ChangeFunc) *Manager {
	return &Manager{
		dial:      dial,
		advertise: advertise,
		onChange:  onChange,
		now:       time.Now,
		owners:    map[string]map[string]Target{},
		links:     map[string]*link{},
	}
}

// Start runs the expiry and transmit loops until ctx is done.
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()

	expiry := time.NewTicker(expiryInterval)
	tx := time.NewTicker(TransmitInterval)
	defer expiry.Stop()
	defer tx.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			for name := range m.links {
				m.stopLocked(name)
			}
			m.mu.Unlock()
			return
		case <-expiry.C:
			m.expire()
		case <-tx.C:
			m.transmitAll()
		}
	}
}

// Set replaces the links that owner wants neighbor discovery on.
func (m *Manager) Set(owner string, targets map[string]Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(targets) == 0 {
		delete(m.owners, owner)
	} else {
		m.owners[owner] = targets
	}
	m.reconcileLocked()
}

// Neighbors returns the current neighbors of a link, sorted.
func (m *Manager) Neighbors(ifName string) []Neighbor {
	m.mu.Lock()
	defer m.mu.Unlock()
	l, ok := m.links[ifName]
	if !ok {
		return nil
	}
	out := make([]Neighbor, 0, len(l.neighbors))
	for _, e := range l.neighbors {
		out = append(out, e.neighbor)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// Flush forgets the neighbors of a link, for example when it goes down.
func (m *Manager) Flush(ifName string) {
	m.mu.Lock()
	l, ok := m.links[ifName]
	changed := ok && len(l.neighbors) > 0
	if changed {
		l.neighbors = map[string]*entry{}
	}
	owners := m.ownersLocked(ifName)
	m.mu.Unlock()
	if changed {
		m.onChange(ifName, owners)
	}
}

func (m *Manager) reconcileLocked() {
	want := map[string]Target{}
	for _, targets := range m.owners {
		for name, t := range targets {
			cur, ok := want[name]
			want[name] = Target{Index: t.Index, Transmit: t.Transmit || (ok && cur.Transmit)}
		}
	}
	for name, l := range m.links {
		if t, ok := want[name]; !ok || t.Index != l.index {
			m.stopLocked(name)
		}
	}
	for name, t := range want {
		if l, ok := m.links[name]; ok {
			if t.Transmit && !l.transmit {
				l.transmit = true
				go m.transmit(l)
			}
			l.transmit = t.Transmit
			continue
		}
		if m.ctx == nil {
			continue
		}
		conn, err := m.dial(t.Index)
		if err != nil {
			logrus.Warnf("neighbor discovery: cannot listen on %s: %v", name, err)
			continue
		}
		ctx, cancel := context.WithCancel(m.ctx)
		l := &link{name: name, index: t.Index, transmit: t.Transmit, conn: conn, cancel: cancel, neighbors: map[string]*entry{}}
		m.links[name] = l
		logrus.Infof("neighbor discovery: listening on %s (transmit=%v)", name, t.Transmit)
		go m.receive(ctx, l)
		if l.transmit {
			go m.transmit(l)
		}
	}
}

func (m *Manager) stopLocked(name string) {
	l, ok := m.links[name]
	if !ok {
		return
	}
	l.cancel()
	delete(m.links, name)
	logrus.Infof("neighbor discovery: stopped on %s", name)
}

func (m *Manager) ownersLocked(ifName string) []string {
	var out []string
	for owner, targets := range m.owners {
		if _, ok := targets[ifName]; ok {
			out = append(out, owner)
		}
	}
	sort.Strings(out)
	return out
}

func (m *Manager) receive(ctx context.Context, l *link) {
	defer l.conn.Close()
	for ctx.Err() == nil {
		frame, err := l.conn.Read()
		if err != nil {
			if ctx.Err() == nil {
				logrus.Warnf("neighbor discovery: read on %s: %v", l.name, err)
				time.Sleep(time.Second)
			}
			continue
		}
		if frame == nil {
			continue
		}
		n, err := ParseFrame(frame)
		if err != nil {
			logrus.Debugf("neighbor discovery: ignoring frame on %s: %v", l.name, err)
			continue
		}
		m.update(l, n)
	}
}

func (m *Manager) update(l *link, n *Neighbor) {
	m.mu.Lock()
	if m.links[l.name] != l {
		m.mu.Unlock()
		return
	}
	key := n.Key()
	changed := false
	if n.TTL == 0 {
		if _, ok := l.neighbors[key]; ok {
			delete(l.neighbors, key)
			changed = true
		}
	} else {
		old, ok := l.neighbors[key]
		if !ok || !sameNeighbor(&old.neighbor, n) {
			changed = true
		}
		l.neighbors[key] = &entry{neighbor: *n, expires: m.now().Add(n.TTL)}
	}
	owners := m.ownersLocked(l.name)
	m.mu.Unlock()
	if changed {
		logrus.Infof("neighbor discovery: %s neighbor %s port %s on %s (ttl %s)", n.Protocol, n.SystemName, n.PortID, l.name, n.TTL)
		m.onChange(l.name, owners)
	}
}

// sameNeighbor compares everything except the TTL.
func sameNeighbor(a, b *Neighbor) bool {
	x, y := *a, *b
	x.TTL, y.TTL = 0, 0
	return reflect.DeepEqual(x, y)
}

func (m *Manager) expire() {
	now := m.now()
	type change struct {
		name   string
		owners []string
	}
	var changes []change
	m.mu.Lock()
	for name, l := range m.links {
		removed := false
		for key, e := range l.neighbors {
			if now.After(e.expires) {
				delete(l.neighbors, key)
				removed = true
			}
		}
		if removed {
			changes = append(changes, change{name, m.ownersLocked(name)})
		}
	}
	m.mu.Unlock()
	for _, c := range changes {
		m.onChange(c.name, c.owners)
	}
}

func (m *Manager) transmitAll() {
	m.mu.Lock()
	var links []*link
	for _, l := range m.links {
		if l.transmit {
			links = append(links, l)
		}
	}
	m.mu.Unlock()
	for _, l := range links {
		m.transmit(l)
	}
}

func (m *Manager) transmit(l *link) {
	if m.advertise == nil {
		return
	}
	a, err := m.advertise(l.name)
	if err != nil || a == nil {
		if err != nil {
			logrus.Debugf("neighbor discovery: no advertisement for %s: %v", l.name, err)
		}
		return
	}
	if err := l.conn.Write(BuildLLDPFrame(a)); err != nil {
		logrus.Debugf("neighbor discovery: send on %s: %v", l.name, err)
	}
}
