package server

import (
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
)

func newClientTestManager(t *testing.T) (*ClientManager, *Registry, *Store, *RuleManager) {
	t.Helper()
	store := NewStore(filepath.Join(t.TempDir(), "data.json"))
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(nil)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	rules := NewRuleManager("127.0.0.1", 10, 0, store, reg, nil, logger)
	t.Cleanup(rules.Shutdown)
	return NewClientManager(store, reg, rules, logger), reg, store, rules
}

func TestClientCRUD(t *testing.T) {
	m, reg, store, rules := newClientTestManager(t)

	view, err := m.Create(ClientInput{ID: "c1", Name: "Client 1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Token) != 48 {
		t.Fatalf("generated token = %q", view.Token)
	}
	if _, ok := reg.Def("c1"); !ok {
		t.Fatal("client not registered")
	}

	if _, err := m.Create(ClientInput{ID: "c1", Name: "dup"}); err == nil {
		t.Fatal("expected duplicate error")
	} else {
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Code != "client_exists" {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	view, err = m.Update("c1", ClientInput{Name: "Renamed"})
	if err != nil {
		t.Fatal(err)
	}
	if view.Name != "Renamed" {
		t.Fatalf("name = %q", view.Name)
	}

	oldToken := view.Token
	view, err = m.RotateToken("c1")
	if err != nil {
		t.Fatal(err)
	}
	if view.Token == oldToken {
		t.Fatal("token was not rotated")
	}

	if _, err := rules.Create(RuleInput{Name: "web", ClientID: "c1", PublicPort: 18080, Target: "127.0.0.1:81"}); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("c1"); err == nil {
		t.Fatal("expected client_in_use error")
	} else {
		var ve *ValidationError
		if !errors.As(err, &ve) || ve.Code != "client_in_use" {
			t.Fatalf("unexpected error: %v", err)
		}
	}

	rulesList := rules.List()
	if err := rules.Delete(rulesList[0].ID); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete("c1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reg.Def("c1"); ok {
		t.Fatal("client still registered after delete")
	}

	data, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Clients) != 0 {
		t.Fatalf("persisted clients: %+v", data.Clients)
	}
}

func TestClientValidation(t *testing.T) {
	m, _, _, _ := newClientTestManager(t)
	cases := []ClientInput{
		{ID: "bad id!", Name: "x"},
		{ID: "c1", Name: ""},
		{ID: "c2", Name: "x", Token: "short"},
	}
	for _, in := range cases {
		if _, err := m.Create(in); err == nil {
			t.Fatalf("expected validation error for %+v", in)
		}
	}
	if _, err := m.Update("missing", ClientInput{Name: "x"}); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("expected ErrClientNotFound, got %v", err)
	}
	if _, err := m.RotateToken("missing"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("expected ErrClientNotFound, got %v", err)
	}
	if err := m.Delete("missing"); !errors.Is(err, ErrClientNotFound) {
		t.Fatalf("expected ErrClientNotFound, got %v", err)
	}
}

func TestClientPersistAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	store := NewStore(path)
	if _, err := store.Load(); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry(nil)
	rules := NewRuleManager("127.0.0.1", 10, 0, store, reg, nil, logger)
	m := NewClientManager(store, reg, rules, logger)
	created, err := m.Create(ClientInput{ID: "c1", Name: "C1", Token: "0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	rules.Shutdown()

	store2 := NewStore(path)
	data, err := store2.Load()
	if err != nil {
		t.Fatal(err)
	}
	if data.Clients == nil || len(data.Clients) != 1 {
		t.Fatalf("persisted clients: %+v", data.Clients)
	}
	if data.Clients[0].ID != "c1" || data.Clients[0].Token != created.Token {
		t.Fatalf("persisted client: %+v", data.Clients[0])
	}
}

func TestClientAutoID(t *testing.T) {
	m, reg, _, _ := newClientTestManager(t)
	view, err := m.Create(ClientInput{Name: "Auto"})
	if err != nil {
		t.Fatal(err)
	}
	if len(view.ID) < 3 || view.ID[:2] != "c_" {
		t.Fatalf("auto id = %q", view.ID)
	}
	if _, ok := reg.Def(view.ID); !ok {
		t.Fatal("auto client not registered")
	}
}
