package server

import (
	"errors"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"natunnel/internal/config"
)

type fakeListener struct {
	ch     chan net.Conn
	addr   net.Addr
	closed chan struct{}
	once   sync.Once
}

func newFakeListener() *fakeListener {
	return &fakeListener{
		ch:     make(chan net.Conn),
		addr:   &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 1},
		closed: make(chan struct{}),
	}
}

func (l *fakeListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.ch:
		return c, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *fakeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *fakeListener) Addr() net.Addr { return l.addr }

func (l *fakeListener) isClosed() bool {
	select {
	case <-l.closed:
		return true
	default:
		return false
	}
}

type fakeListenRegistry struct {
	mu        sync.Mutex
	listeners map[string]*fakeListener
	failAddr  map[string]error
}

func (r *fakeListenRegistry) Listen(addr string) (net.Listener, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err, ok := r.failAddr[addr]; ok {
		return nil, err
	}
	ln := newFakeListener()
	r.listeners[addr] = ln
	return ln, nil
}

func (r *fakeListenRegistry) get(addr string) *fakeListener {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.listeners[addr]
}

func (r *fakeListenRegistry) fail(addr string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failAddr[addr] = err
}

func (r *fakeListenRegistry) unfail(addr string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.failAddr, addr)
}

func newTestManager(t *testing.T) (*RuleManager, *fakeListenRegistry, *Store) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "data.json"))
	reg := NewRegistry([]config.ClientDef{{ID: "c1", Name: "Client 1", Token: "0123456789abcdef"}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewRuleManager("127.0.0.1", 10, 0, store, reg, nil, logger)
	fr := &fakeListenRegistry{
		listeners: make(map[string]*fakeListener),
		failAddr:  make(map[string]error),
	}
	m.SetListenFunc(fr.Listen)
	t.Cleanup(m.Shutdown)
	return m, fr, store
}

func TestRuleCRUD(t *testing.T) {
	m, fr, store := newTestManager(t)

	view, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != "listening" {
		t.Fatalf("status = %s", view.Status)
	}
	if view.ClientName != "Client 1" || view.ClientOnline {
		t.Fatalf("client fields: %+v", view)
	}
	ln := fr.get("127.0.0.1:18080")
	if ln == nil || ln.isClosed() {
		t.Fatal("listener not bound")
	}

	if _, err := m.Create(RuleInput{Name: "web2", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:82"}); err == nil {
		t.Fatal("expected duplicate port error")
	} else {
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Code != "port_in_use" {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	view, err = m.Update(view.ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:82", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.Target != "127.0.0.1:82" {
		t.Fatalf("target = %s", view.Target)
	}
	if ln.isClosed() {
		t.Fatal("listener closed on target-only update")
	}

	view, err = m.Update(view.ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18081, Target: "127.0.0.1:82", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if !ln.isClosed() {
		t.Fatal("old listener not closed after port change")
	}
	if fr.get("127.0.0.1:18081") == nil {
		t.Fatal("new listener not bound")
	}

	view, err = m.Update(view.ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18081, Target: "127.0.0.1:82", Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != "disabled" {
		t.Fatalf("status = %s", view.Status)
	}

	if err := m.Delete(view.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Get(view.ID); ok {
		t.Fatal("rule still present after delete")
	}
	if err := m.Delete(view.ID); !errors.Is(err, ErrRuleNotFound) {
		t.Fatalf("expected ErrRuleNotFound, got %v", err)
	}

	data, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Rules) != 0 {
		t.Fatalf("persisted rules: %+v", data.Rules)
	}
}

func TestRuleBindFailure(t *testing.T) {
	m, fr, _ := newTestManager(t)
	fr.fail("127.0.0.1:18080", errors.New("address already in use"))
	if _, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Enabled: true}); err == nil {
		t.Fatal("expected bind error")
	}
	if len(m.List()) != 0 {
		t.Fatal("rule should not be created on bind failure")
	}
}

func TestRuleValidation(t *testing.T) {
	m, _, _ := newTestManager(t)
	cases := []RuleInput{
		{Name: "", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81"},
		{Name: "x", ClientID: "nope", PublicPort: 18080, Target: "127.0.0.1:81"},
		{Name: "x", ClientID: "c1", PublicPort: 0, Target: "127.0.0.1:81"},
		{Name: "x", ClientID: "c1", PublicPort: 18080, Target: "no-port"},
	}
	for _, in := range cases {
		if _, err := m.Create(in); err == nil {
			t.Fatalf("expected validation error for %+v", in)
		}
	}
}

func TestRuleLoadAndRetry(t *testing.T) {
	m, fr, _ := newTestManager(t)
	now := time.Now().UTC()
	rule := Rule{ID: "r_0123456789abcdef", Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Protocol: "tcp", Enabled: true, CreatedAt: now, UpdatedAt: now}
	fr.fail("127.0.0.1:18080", errors.New("address already in use"))
	if err := m.Load([]Rule{rule}); err != nil {
		t.Fatal(err)
	}
	views := m.List()
	if len(views) != 1 || views[0].Status != "error" {
		t.Fatalf("views = %+v", views)
	}
	fr.unfail("127.0.0.1:18080")
	view, err := m.Update(rule.ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.Status != "listening" {
		t.Fatalf("status = %s", view.Status)
	}
}

func TestRuleOfflineClient(t *testing.T) {
	m, _, _ := newTestManager(t)
	view, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if view.ClientOnline {
		t.Fatal("client should be offline")
	}
}

func TestRuleDomainValidation(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Domain: "bad domain!"}); err == nil {
		t.Fatal("expected domain validation error")
	}
	view, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Domain: "app.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Domain != "app.example.com" || view.CertStatus != "none" {
		t.Fatalf("view = %+v", view)
	}
}

func TestRuleDomainListenAddr(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "data.json"))
	reg := NewRegistry([]config.ClientDef{{ID: "c1", Name: "Client 1", Token: "0123456789abcdef"}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := NewRuleManager("0.0.0.0", 10, 0, store, reg, nil, logger)
	fr := &fakeListenRegistry{
		listeners: make(map[string]*fakeListener),
		failAddr:  make(map[string]error),
	}
	m.SetListenFunc(fr.Listen)
	t.Cleanup(m.Shutdown)

	if _, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if fr.get("0.0.0.0:18080") == nil {
		t.Fatal("expected public bind without domain")
	}

	view, err := m.Update(m.List()[0].ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Domain: "app.example.com", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if fr.get("127.0.0.1:18080") == nil {
		t.Fatal("expected localhost bind with domain")
	}
	if !fr.get("0.0.0.0:18080").isClosed() {
		t.Fatal("old public listener should be closed")
	}

	if _, err := m.Update(view.ID, RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", Domain: "", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if fr.get("0.0.0.0:18080") == nil {
		t.Fatal("expected public bind after unbinding domain")
	}
}

func TestRuleAccessTokenValidation(t *testing.T) {
	m, _, _ := newTestManager(t)
	if _, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", AccessToken: "short"}); err == nil {
		t.Fatal("expected access token validation error")
	}
	view, err := m.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81", AccessToken: "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	if view.AccessToken != "0123456789abcdef" {
		t.Fatalf("access token = %q", view.AccessToken)
	}
}
