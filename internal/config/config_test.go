package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cfg.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

const minimalServer = `
auth:
  admin_password: "secret"
clients:
  - id: "home-nas"
    name: "NAS"
    token: "0123456789abcdef"
`

func TestLoadServerDefaults(t *testing.T) {
	cfg, err := LoadServer(writeFile(t, minimalServer))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.ControlAddr != "0.0.0.0:7000" {
		t.Fatalf("control addr = %q", cfg.Server.ControlAddr)
	}
	if cfg.Server.AdminAddr != "127.0.0.1:7500" {
		t.Fatalf("admin addr = %q", cfg.Server.AdminAddr)
	}
	if cfg.Mux.MaxStreamWindow != 512*1024 {
		t.Fatalf("window = %d", cfg.Mux.MaxStreamWindow)
	}
	if cfg.Auth.SessionTTL.Std() != 24*time.Hour {
		t.Fatalf("ttl = %v", cfg.Auth.SessionTTL.Std())
	}
	if cfg.Limits.MaxRules != 200 {
		t.Fatalf("max rules = %d", cfg.Limits.MaxRules)
	}
}

func TestLoadServerUnknownField(t *testing.T) {
	_, err := LoadServer(writeFile(t, minimalServer+"\nunknown_field: 1\n"))
	if err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestLoadServerDuplicateClientID(t *testing.T) {
	_, err := LoadServer(writeFile(t, minimalServer+`  - id: "home-nas"
    name: "dup"
    token: "0123456789abcdef"
`))
	if err == nil {
		t.Fatal("expected duplicate client id error")
	}
}

func TestLoadServerPasswordPair(t *testing.T) {
	_, err := LoadServer(writeFile(t, `
auth:
  admin_password: "a"
  admin_password_bcrypt: "b"
clients:
  - id: "c"
    name: "c"
    token: "0123456789abcdef"
`))
	if err == nil {
		t.Fatal("expected password pair error")
	}
}

func TestLoadServerTLSRequiresCert(t *testing.T) {
	_, err := LoadServer(writeFile(t, minimalServer+"\ntls:\n  enabled: true\n"))
	if err == nil {
		t.Fatal("expected tls cert error")
	}
}

func TestDurationParse(t *testing.T) {
	cfg, err := LoadServer(writeFile(t, minimalServer+"\nserver:\n  shutdown_timeout: 15s\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.ShutdownTimeout.Std() != 15*time.Second {
		t.Fatalf("got %v", cfg.Server.ShutdownTimeout.Std())
	}
}

func TestLoadClientDefaults(t *testing.T) {
	cfg, err := LoadClient(writeFile(t, `
server_addr: "127.0.0.1:7000"
client_id: "home-nas"
token: "0123456789abcdef"
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Reconnect.MinInterval.Std() != time.Second {
		t.Fatalf("min interval = %v", cfg.Reconnect.MinInterval.Std())
	}
	if cfg.Dial.Timeout.Std() != 5*time.Second {
		t.Fatalf("dial timeout = %v", cfg.Dial.Timeout.Std())
	}
	if cfg.Mux.MaxStreamWindow != 512*1024 {
		t.Fatalf("window = %d", cfg.Mux.MaxStreamWindow)
	}
}

func TestLoadClientInvalidJitter(t *testing.T) {
	_, err := LoadClient(writeFile(t, `
server_addr: "127.0.0.1:7000"
client_id: "home-nas"
token: "0123456789abcdef"
reconnect:
  jitter: 1.5
`))
	if err == nil {
		t.Fatal("expected jitter error")
	}
}

func TestLoadClientInvalidTarget(t *testing.T) {
	_, err := LoadClient(writeFile(t, `
server_addr: "127.0.0.1:7000"
client_id: "home-nas"
token: "0123456789abcdef"
allowed_targets: ["not-a-host-port"]
`))
	if err == nil {
		t.Fatal("expected allowed_targets error")
	}
}

func TestLoadServerEmptyClients(t *testing.T) {
	cfg, err := LoadServer(writeFile(t, `
auth:
  admin_password: "secret"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Clients) != 0 {
		t.Fatalf("clients = %+v", cfg.Clients)
	}
}

func TestLoadServerClientEndpoint(t *testing.T) {
	cfg, err := LoadServer(writeFile(t, minimalServer+"\nserver:\n  client_endpoint: \"1.2.3.4:7000\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.ClientEndpoint != "1.2.3.4:7000" {
		t.Fatalf("client endpoint = %q", cfg.Server.ClientEndpoint)
	}
	if _, err := LoadServer(writeFile(t, minimalServer+"\nserver:\n  client_endpoint: \"bad\"\n")); err == nil {
		t.Fatal("expected invalid client_endpoint error")
	}
}

func TestLoadServerNginx(t *testing.T) {
	cfg, err := LoadServer(writeFile(t, minimalServer+"\nnginx:\n  enabled: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Nginx.Enabled || cfg.Nginx.SitesDir == "" || cfg.Nginx.CertsDir == "" {
		t.Fatalf("nginx defaults: %+v", cfg.Nginx)
	}
	_, err = LoadServer(writeFile(t, minimalServer+"\nnginx:\n  enabled: true\n  sites_dir: \"\"\n  enabled_dir: \"\"\n  webroot: \"\"\n  certs_dir: \"\"\n  certbot_bin: \"\"\n  reload_cmd: \"\"\n"))
	if err == nil {
		t.Fatal("expected nginx validation error")
	}
}
