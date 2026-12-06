package server

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"natunnel/internal/config"
)

func TestNginxSyncSite(t *testing.T) {
	dir := t.TempDir()
	cfg := config.NginxConfig{
		Enabled:    true,
		SitesDir:   filepath.Join(dir, "sites"),
		EnabledDir: filepath.Join(dir, "enabled"),
		Webroot:    filepath.Join(dir, "webroot"),
		CertsDir:   filepath.Join(dir, "certs"),
		CertbotBin: "true",
		ReloadCmd:  "true",
	}
	if err := os.MkdirAll(cfg.Webroot, 0o755); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewNginxManager(cfg, logger)
	if err := n.SyncSite("app.example.com", 18080, ""); err != nil {
		t.Fatal(err)
	}
	site := filepath.Join(cfg.SitesDir, "natunnel-app-example-com.conf")
	data, err := os.ReadFile(site)
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"server_name app.example.com;",
		"listen 443 ssl",
		"proxy_pass http://127.0.0.1:18080;",
		"proxy_set_header Host 127.0.0.1;",
		"proxy_buffering off",
		".well-known/acme-challenge/",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("site config missing %q:\n%s", want, content)
		}
	}
	link := filepath.Join(cfg.EnabledDir, "natunnel-app-example-com.conf")
	if _, err := os.Lstat(link); err != nil {
		t.Fatalf("site not enabled: %v", err)
	}
	if err := n.RemoveSite("app.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(site); !os.IsNotExist(err) {
		t.Fatal("site file not removed")
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Fatal("site symlink not removed")
	}
}

func TestNginxSyncSiteWithAccessToken(t *testing.T) {
	dir := t.TempDir()
	cfg := config.NginxConfig{
		Enabled:    true,
		SitesDir:   filepath.Join(dir, "sites"),
		EnabledDir: filepath.Join(dir, "enabled"),
		Webroot:    filepath.Join(dir, "webroot"),
		CertsDir:   filepath.Join(dir, "certs"),
		CertbotBin: "true",
		ReloadCmd:  "true",
	}
	if err := os.MkdirAll(cfg.Webroot, 0o755); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	n := NewNginxManager(cfg, logger)
	const token = "0123456789abcdef0123456789abcdef"
	if err := n.SyncSite("app.example.com", 18080, token); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(cfg.SitesDir, "natunnel-app-example-com.conf"))
	if err != nil {
		t.Fatal(err)
	}
	content := string(data)
	for _, want := range []string{
		"set $natunnel_ok 0;",
		`if ($http_authorization = "Bearer ` + token + `")`,
		`if ($arg_token = "` + token + `")`,
		"if ($natunnel_ok = 0)",
		"return 401;",
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("site config missing %q:\n%s", want, content)
		}
	}
	if err := n.RemoveSite("app.example.com"); err != nil {
		t.Fatal(err)
	}
}
