package server

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"natunnel/internal/config"
)

var domainPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62})(\.[a-z0-9]([a-z0-9-]{0,62}))+$`)

// NginxManager keeps per-rule nginx sites in sync and issues Let's Encrypt
// certificates via certbot. It requires nginx and certbot on the server host.
type NginxManager struct {
	cfg    config.NginxConfig
	logger *slog.Logger
	mu     sync.Mutex
}

func NewNginxManager(cfg config.NginxConfig, logger *slog.Logger) *NginxManager {
	return &NginxManager{cfg: cfg, logger: logger}
}

func (n *NginxManager) siteFile(domain string) string {
	return filepath.Join(n.cfg.SitesDir, "natunnel-"+strings.ReplaceAll(domain, ".", "-")+".conf")
}

func (n *NginxManager) certPath(domain string) (cert, key string) {
	dir := filepath.Join(n.cfg.CertsDir, domain)
	return filepath.Join(dir, "fullchain.pem"), filepath.Join(dir, "privkey.pem")
}

func (n *NginxManager) certExists(domain string) bool {
	cert, key := n.certPath(domain)
	if _, err := os.Stat(cert); err != nil {
		return false
	}
	_, err := os.Stat(key)
	return err == nil
}

// SyncSite writes the site config for domain, issues a certificate when missing
// and reloads nginx. A non-empty accessToken requires Bearer auth or ?token=.
func (n *NginxManager) SyncSite(domain string, port int, accessToken string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.writeHTTPBlock(domain); err != nil {
		return err
	}
	if err := n.reload(); err != nil {
		return err
	}
	if !n.certExists(domain) {
		if err := n.issueCert(domain); err != nil {
			return err
		}
	}
	if err := n.writeFullBlock(domain, port, accessToken); err != nil {
		return err
	}
	if err := n.enableSite(domain); err != nil {
		return err
	}
	return n.reload()
}

// RemoveSite removes the site config and reloads nginx.
func (n *NginxManager) RemoveSite(domain string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	src := n.siteFile(domain)
	dst := filepath.Join(n.cfg.EnabledDir, filepath.Base(src))
	_ = os.Remove(dst)
	_ = os.Remove(src)
	return n.reload()
}

func (n *NginxManager) writeHTTPBlock(domain string) error {
	content := fmt.Sprintf(`# managed by natunnel
server {
    listen 80;
    listen [::]:80;
    server_name %s;

    location /.well-known/acme-challenge/ {
        root %s;
    }

    location / {
        return 301 https://$host$request_uri;
    }
}
`, domain, n.cfg.Webroot)
	return n.writeFile(n.siteFile(domain), content)
}

func (n *NginxManager) writeFullBlock(domain string, port int, accessToken string) error {
	cert, key := n.certPath(domain)
	authCheck := ""
	if accessToken != "" {
		authCheck = fmt.Sprintf(`        set $natunnel_ok 0;
        if ($http_authorization = "Bearer %s") {
            set $natunnel_ok 1;
        }
        if ($arg_token = "%s") {
            set $natunnel_ok 1;
        }
        if ($natunnel_ok = 0) {
            return 401;
        }
`, accessToken, accessToken)
	}
	content := fmt.Sprintf(`# managed by natunnel
server {
    listen 80;
    listen [::]:80;
    server_name %s;

    location /.well-known/acme-challenge/ {
        root %s;
    }

    location / {
        return 301 https://$host$request_uri;
    }
}

server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name %s;

    ssl_certificate     %s;
    ssl_certificate_key %s;
    ssl_protocols       TLSv1.2 TLSv1.3;
    ssl_session_cache   shared:natunnel_ssl:10m;
    ssl_session_timeout 1d;

    client_max_body_size 100m;

    location / {
%s        proxy_pass http://127.0.0.1:%d;
        proxy_http_version 1.1;
        # 上游服务（如 magpie）会拒绝以站点域名访问的浏览器请求，统一改写为本地 Host
        proxy_set_header Host 127.0.0.1;
        # 上游服务可能拒绝携带转发头的请求，此处全部剥离
        proxy_set_header X-Forwarded-For "";
        proxy_set_header X-Forwarded-Proto "";
        proxy_set_header X-Forwarded-Host "";
        proxy_set_header X-Real-IP "";
        proxy_set_header Forwarded "";
        proxy_set_header CF-Connecting-IP "";
        proxy_set_header CF-IPCountry "";
        proxy_set_header CF-Ray "";
        proxy_set_header CF-Visitor "";
        proxy_set_header CDN-Loop "";
        proxy_buffering off;
        proxy_cache off;
        proxy_read_timeout 300s;
        proxy_send_timeout 300s;
        chunked_transfer_encoding on;
    }
}
`, domain, n.cfg.Webroot, domain, cert, key, authCheck, port)
	return n.writeFile(n.siteFile(domain), content)
}

func (n *NginxManager) writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("写入 nginx 配置失败：%w", err)
	}
	return nil
}

func (n *NginxManager) enableSite(domain string) error {
	src := n.siteFile(domain)
	dst := filepath.Join(n.cfg.EnabledDir, filepath.Base(src))
	if err := os.MkdirAll(n.cfg.EnabledDir, 0o755); err != nil {
		return err
	}
	_ = os.Remove(dst)
	if err := os.Symlink(src, dst); err != nil {
		return fmt.Errorf("启用 nginx 站点失败：%w", err)
	}
	return nil
}

func (n *NginxManager) issueCert(domain string) error {
	args := []string{"certonly", "--webroot", "-w", n.cfg.Webroot, "-d", domain, "--non-interactive", "--agree-tos"}
	if n.cfg.CertbotEmail != "" {
		args = append(args, "-m", n.cfg.CertbotEmail)
	} else {
		args = append(args, "--register-unsafely-without-email")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.cfg.CertbotBin, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 400 {
			msg = msg[len(msg)-400:]
		}
		return fmt.Errorf("certbot 签发 %s 失败：%v：%s", domain, err, msg)
	}
	n.logger.Info("certificate issued", "domain", domain)
	return nil
}

func (n *NginxManager) reload() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", n.cfg.ReloadCmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("nginx 重载失败：%v：%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}
