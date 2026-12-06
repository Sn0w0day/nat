package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"natunnel/internal/config"
)

func TestStoreRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	s := NewStore(path)
	data, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if data.Rules != nil || data.Clients != nil || data.Settings != nil {
		t.Fatalf("unexpected empty data: %+v", data)
	}
	now := time.Now().UTC().Truncate(time.Second)
	rules := []Rule{{
		ID:         "r_0123456789abcdef",
		Name:       "web",
		ClientID:   "c1",
		PublicPort: 8080,
		Target:     "127.0.0.1:81",
		Protocol:   "tcp",
		Enabled:    true,
		CreatedAt:  now,
		UpdatedAt:  now,
	}}
	clients := []config.ClientDef{{ID: "c1", Name: "Client 1", Token: "0123456789abcdef"}}
	if err := s.Update(func(d *dataFile) {
		d.Rules = rules
		d.Clients = clients
		d.Settings = &Settings{AdminPasswordHash: "$2a$10$fakehash"}
	}); err != nil {
		t.Fatal(err)
	}
	out, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Rules) != 1 || out.Rules[0].ID != rules[0].ID || out.Rules[0].PublicPort != 8080 {
		t.Fatalf("unexpected rules: %+v", out.Rules)
	}
	if !out.Rules[0].CreatedAt.Equal(now) {
		t.Fatalf("created_at mismatch: %v", out.Rules[0].CreatedAt)
	}
	if len(out.Clients) != 1 || out.Clients[0].Token != clients[0].Token {
		t.Fatalf("unexpected clients: %+v", out.Clients)
	}
	if out.Settings == nil || out.Settings.AdminPasswordHash != "$2a$10$fakehash" {
		t.Fatalf("unexpected settings: %+v", out.Settings)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("data file mode = %v", info.Mode().Perm())
	}
}

func TestStoreCorrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path).Load(); err == nil {
		t.Fatal("expected parse error")
	}
}

func TestStoreVersionMismatch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.json")
	if err := os.WriteFile(path, []byte(`{"version":99,"rules":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(path).Load(); err == nil {
		t.Fatal("expected version error")
	}
}

func TestStoreUpdateFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing-dir", "data.json")
	s := NewStore(path)
	if _, err := s.Load(); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(d *dataFile) {
		d.Clients = []config.ClientDef{{ID: "c1", Name: "C1", Token: "0123456789abcdef"}}
	}); err == nil {
		t.Fatal("expected save error for missing directory")
	}
}
