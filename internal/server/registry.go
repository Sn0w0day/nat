package server

import (
	"errors"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"natunnel/internal/config"
)

type ClientSession struct {
	ID            string
	Name          string
	RemoteAddr    string
	Version       string
	ConnectedAt   time.Time
	ActiveStreams atomic.Int64
	session       *yamux.Session
	closeOnce     sync.Once
}

func NewClientSession(def config.ClientDef, session *yamux.Session, remoteAddr, ver string) *ClientSession {
	cs := &ClientSession{
		ID:          def.ID,
		Name:        def.Name,
		RemoteAddr:  remoteAddr,
		Version:     ver,
		ConnectedAt: time.Now(),
		session:     session,
	}
	return cs
}

func (cs *ClientSession) Session() *yamux.Session {
	return cs.session
}

func (cs *ClientSession) Close() error {
	var err error
	cs.closeOnce.Do(func() {
		err = cs.session.Close()
	})
	return err
}

type clientState struct {
	def      config.ClientDef
	cs       *ClientSession
	lastSeen time.Time
}

var ErrClientExists = errors.New("client already exists")

type Registry struct {
	mu      sync.RWMutex
	clients map[string]*clientState
}

func NewRegistry(defs []config.ClientDef) *Registry {
	r := &Registry{clients: make(map[string]*clientState, len(defs))}
	for _, d := range defs {
		r.clients[d.ID] = &clientState{def: d}
	}
	return r
}

func (r *Registry) Def(id string) (config.ClientDef, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	st, ok := r.clients[id]
	if !ok {
		return config.ClientDef{}, false
	}
	return st.def, true
}

// Register stores cs and returns the session it replaced, if any.
func (r *Registry) Register(cs *ClientSession) (old *ClientSession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.clients[cs.ID]
	if !ok {
		st = &clientState{def: config.ClientDef{ID: cs.ID, Name: cs.Name}}
		r.clients[cs.ID] = st
	}
	old = st.cs
	st.cs = cs
	st.lastSeen = time.Now()
	return old
}

// Unregister removes cs only if it is still the current session.
func (r *Registry) Unregister(cs *ClientSession) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.clients[cs.ID]
	if !ok {
		return
	}
	if st.cs == cs {
		st.cs = nil
		st.lastSeen = time.Now()
	}
}

func (r *Registry) Get(id string) (*ClientSession, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	st, ok := r.clients[id]
	if !ok || st.cs == nil {
		return nil, false
	}
	return st.cs, true
}

// Lookup returns the client display name and online state in one lock.
func (r *Registry) Lookup(id string) (name string, online bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	st, ok := r.clients[id]
	if !ok {
		return "", false
	}
	return st.def.Name, st.cs != nil
}

// Add registers a new client definition; it fails if the ID already exists.
func (r *Registry) Add(def config.ClientDef) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.clients[def.ID]; exists {
		return ErrClientExists
	}
	r.clients[def.ID] = &clientState{def: def}
	return nil
}

// Update replaces a client definition and returns the previous one.
func (r *Registry) Update(def config.ClientDef) (config.ClientDef, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.clients[def.ID]
	if !ok {
		return config.ClientDef{}, false
	}
	old := st.def
	st.def = def
	return old, true
}

// Remove deletes a client definition and returns its live session, if any.
func (r *Registry) Remove(id string) (*ClientSession, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.clients[id]
	if !ok {
		return nil, false
	}
	delete(r.clients, id)
	return st.cs, true
}

// Defs returns a sorted snapshot of configured clients for persistence.
func (r *Registry) Defs() []config.ClientDef {
	r.mu.RLock()
	defer r.mu.RUnlock()
	defs := make([]config.ClientDef, 0, len(r.clients))
	for _, st := range r.clients {
		defs = append(defs, st.def)
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].ID < defs[j].ID })
	return defs
}

func (r *Registry) View(id string) (ClientView, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	st, ok := r.clients[id]
	if !ok {
		return ClientView{}, false
	}
	return clientViewFromState(st), true
}

func (r *Registry) List() []ClientView {
	r.mu.RLock()
	views := make([]ClientView, 0, len(r.clients))
	for _, st := range r.clients {
		views = append(views, clientViewFromState(st))
	}
	r.mu.RUnlock()
	sort.Slice(views, func(i, j int) bool { return views[i].ID < views[j].ID })
	return views
}

func clientViewFromState(st *clientState) ClientView {
	v := ClientView{ID: st.def.ID, Name: st.def.Name, Token: st.def.Token}
	if st.cs != nil {
		v.Online = true
		v.RemoteAddr = st.cs.RemoteAddr
		v.Version = st.cs.Version
		connectedAt := st.cs.ConnectedAt
		v.ConnectedAt = &connectedAt
		lastSeen := time.Now()
		v.LastSeen = &lastSeen
		v.ActiveStreams = st.cs.ActiveStreams.Load()
	} else if !st.lastSeen.IsZero() {
		lastSeen := st.lastSeen
		v.LastSeen = &lastSeen
	}
	return v
}

func (r *Registry) CloseAll() {
	r.mu.RLock()
	sessions := make([]*ClientSession, 0, len(r.clients))
	for _, st := range r.clients {
		if st.cs != nil {
			sessions = append(sessions, st.cs)
		}
	}
	r.mu.RUnlock()
	for _, cs := range sessions {
		_ = cs.Close()
	}
}

type ClientView struct {
	ID            string     `json:"id"`
	Name          string     `json:"name"`
	Token         string     `json:"token"`
	Online        bool       `json:"online"`
	RemoteAddr    string     `json:"remote_addr"`
	Version       string     `json:"version"`
	ConnectedAt   *time.Time `json:"connected_at"`
	LastSeen      *time.Time `json:"last_seen"`
	ActiveStreams int64      `json:"active_streams"`
}
