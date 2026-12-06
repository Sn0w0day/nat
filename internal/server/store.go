package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"natunnel/internal/config"
)

const dataVersion = 1

type Rule struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	ClientID    string    `json:"client_id"`
	PublicPort  int       `json:"public_port"`
	Target      string    `json:"target"`
	Protocol    string    `json:"protocol"`
	Domain      string    `json:"domain,omitempty"`
	AccessToken string    `json:"access_token,omitempty"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Settings holds runtime-changeable settings persisted alongside rules.
type Settings struct {
	AdminPasswordHash string `json:"admin_password_hash,omitempty"`
}

type dataFile struct {
	Version  int                `json:"version"`
	Rules    []Rule             `json:"rules"`
	Clients  []config.ClientDef `json:"clients"`
	Settings *Settings          `json:"settings,omitempty"`
}

func (d dataFile) clone() dataFile {
	out := dataFile{Version: d.Version}
	if d.Rules != nil {
		out.Rules = append([]Rule(nil), d.Rules...)
	}
	if d.Clients != nil {
		out.Clients = append([]config.ClientDef(nil), d.Clients...)
	}
	if d.Settings != nil {
		settings := *d.Settings
		out.Settings = &settings
	}
	return out
}

type Store struct {
	mu   sync.Mutex
	path string
	data dataFile
}

func NewStore(path string) *Store {
	return &Store{path: path}
}

// Load reads the data file into memory and returns a snapshot for startup use.
func (s *Store) Load() (*dataFile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		s.data = dataFile{Version: dataVersion}
		snap := s.data.clone()
		return &snap, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read data file: %w", err)
	}
	var df dataFile
	if err := json.Unmarshal(data, &df); err != nil {
		return nil, fmt.Errorf("parse data file %s: %w", s.path, err)
	}
	if df.Version != dataVersion {
		return nil, fmt.Errorf("data file %s: unsupported version %d", s.path, df.Version)
	}
	s.data = df
	snap := df.clone()
	return &snap, nil
}

// Update mutates a copy of the data and persists it atomically before committing.
func (s *Store) Update(fn func(d *dataFile)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.data.clone()
	next.Version = dataVersion
	fn(&next)
	if next.Rules == nil {
		next.Rules = []Rule{}
	}
	if next.Clients == nil {
		next.Clients = []config.ClientDef{}
	}
	if err := s.save(next); err != nil {
		return err
	}
	s.data = next
	return nil
}

func (s *Store) save(df dataFile) error {
	data, err := json.MarshalIndent(df, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	tmp, err := os.CreateTemp(dir, ".data-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp data file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
