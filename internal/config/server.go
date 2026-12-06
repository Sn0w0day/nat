package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

func ParseLogLevel(s string) slog.Level {
	switch strings.ToLower(s) {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

type MuxConfig struct {
	AcceptBacklog          int      `yaml:"accept_backlog"`
	KeepAliveInterval      Duration `yaml:"keepalive_interval"`
	ConnectionWriteTimeout Duration `yaml:"connection_write_timeout"`
	MaxStreamWindow        uint32   `yaml:"max_stream_window"`
	StreamOpenTimeout      Duration `yaml:"stream_open_timeout"`
	StreamCloseTimeout     Duration `yaml:"stream_close_timeout"`
}

type TLSConfig struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

type AuthConfig struct {
	AdminPassword       string   `yaml:"admin_password"`
	AdminPasswordBcrypt string   `yaml:"admin_password_bcrypt"`
	SessionTTL          Duration `yaml:"session_ttl"`
	SessionSecret       string   `yaml:"session_secret"`
	CookieSecure        bool     `yaml:"cookie_secure"`
	TrustProxy          bool     `yaml:"trust_proxy"`
	LoginRateLimit      int      `yaml:"login_rate_limit"`
}

type ClientDef struct {
	ID    string `yaml:"id" json:"id"`
	Name  string `yaml:"name" json:"name"`
	Token string `yaml:"token" json:"token"`
}

type ServerSection struct {
	ControlAddr     string   `yaml:"control_addr"`
	AdminAddr       string   `yaml:"admin_addr"`
	PublicBindAddr  string   `yaml:"public_bind_addr"`
	ClientEndpoint  string   `yaml:"client_endpoint"`
	DataFile        string   `yaml:"data_file"`
	LogLevel        string   `yaml:"log_level"`
	ShutdownTimeout Duration `yaml:"shutdown_timeout"`
	DrainTimeout    Duration `yaml:"drain_timeout"`
}

type NginxConfig struct {
	Enabled      bool   `yaml:"enabled"`
	SitesDir     string `yaml:"sites_dir"`
	EnabledDir   string `yaml:"enabled_dir"`
	Webroot      string `yaml:"webroot"`
	CertsDir     string `yaml:"certs_dir"`
	CertbotBin   string `yaml:"certbot_bin"`
	CertbotEmail string `yaml:"certbot_email"`
	ReloadCmd    string `yaml:"reload_cmd"`
}

type ServerLimits struct {
	HandshakeTimeout Duration `yaml:"handshake_timeout"`
	AuthRateLimit    int      `yaml:"auth_rate_limit"`
	MaxRules         int      `yaml:"max_rules"`
}

type ServerConfig struct {
	Server  ServerSection `yaml:"server"`
	TLS     TLSConfig     `yaml:"tls"`
	Auth    AuthConfig    `yaml:"auth"`
	Clients []ClientDef   `yaml:"clients"`
	Mux     MuxConfig     `yaml:"mux"`
	Limits  ServerLimits  `yaml:"limits"`
	Nginx   NginxConfig   `yaml:"nginx"`
}

func DefaultMuxConfig() MuxConfig {
	return MuxConfig{
		AcceptBacklog:          256,
		KeepAliveInterval:      Duration(30 * time.Second),
		ConnectionWriteTimeout: Duration(10 * time.Second),
		MaxStreamWindow:        512 * 1024,
		StreamOpenTimeout:      Duration(15 * time.Second),
		StreamCloseTimeout:     Duration(5 * time.Minute),
	}
}

func DefaultServerConfig() ServerConfig {
	return ServerConfig{
		Server: ServerSection{
			ControlAddr:     "0.0.0.0:7000",
			AdminAddr:       "127.0.0.1:7500",
			PublicBindAddr:  "0.0.0.0",
			DataFile:        "./data.json",
			LogLevel:        "info",
			ShutdownTimeout: Duration(10 * time.Second),
			DrainTimeout:    Duration(0),
		},
		Auth: AuthConfig{
			SessionTTL:     Duration(24 * time.Hour),
			LoginRateLimit: 5,
		},
		Mux: DefaultMuxConfig(),
		Limits: ServerLimits{
			HandshakeTimeout: Duration(10 * time.Second),
			AuthRateLimit:    10,
			MaxRules:         200,
		},
		Nginx: NginxConfig{
			SitesDir:   "/etc/nginx/sites-available",
			EnabledDir: "/etc/nginx/sites-enabled",
			Webroot:    "/var/www/html",
			CertsDir:   "/etc/letsencrypt/live",
			CertbotBin: "certbot",
			ReloadCmd:  "systemctl reload nginx",
		},
	}
}

func LoadServer(path string) (*ServerConfig, error) {
	cfg := DefaultServerConfig()
	if err := loadYAML(path, &cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *ServerConfig) Validate() error {
	if err := validateAddr(c.Server.ControlAddr, "server.control_addr"); err != nil {
		return err
	}
	if err := validateAddr(c.Server.AdminAddr, "server.admin_addr"); err != nil {
		return err
	}
	if c.Server.PublicBindAddr == "" {
		return errors.New("server.public_bind_addr must not be empty")
	}
	if c.Server.ClientEndpoint != "" {
		if err := validateAddr(c.Server.ClientEndpoint, "server.client_endpoint"); err != nil {
			return err
		}
	}
	if c.Server.DataFile == "" {
		return errors.New("server.data_file must not be empty")
	}
	switch c.Server.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("server.log_level must be debug|info|warn|error, got %q", c.Server.LogLevel)
	}
	if c.Server.ShutdownTimeout.Std() <= 0 {
		return errors.New("server.shutdown_timeout must be positive")
	}
	if c.Server.DrainTimeout.Std() < 0 {
		return errors.New("server.drain_timeout must not be negative")
	}
	if c.TLS.Enabled {
		if c.TLS.CertFile == "" || c.TLS.KeyFile == "" {
			return errors.New("tls.cert_file and tls.key_file are required when tls.enabled is true")
		}
	}
	if (c.Auth.AdminPassword == "") == (c.Auth.AdminPasswordBcrypt == "") {
		return errors.New("exactly one of auth.admin_password and auth.admin_password_bcrypt must be set")
	}
	if c.Auth.SessionTTL.Std() <= 0 {
		return errors.New("auth.session_ttl must be positive")
	}
	if c.Auth.LoginRateLimit < 0 {
		return errors.New("auth.login_rate_limit must not be negative")
	}
	seen := make(map[string]struct{}, len(c.Clients))
	for i, cl := range c.Clients {
		if !clientIDPattern.MatchString(cl.ID) {
			return fmt.Errorf("clients[%d].id %q must match %s", i, cl.ID, clientIDPattern)
		}
		if cl.Name == "" {
			return fmt.Errorf("clients[%d].name must not be empty", i)
		}
		if len(cl.Token) < 16 {
			return fmt.Errorf("clients[%d].token must be at least 16 bytes", i)
		}
		if _, dup := seen[cl.ID]; dup {
			return fmt.Errorf("duplicate client id %q", cl.ID)
		}
		seen[cl.ID] = struct{}{}
	}
	if err := validateMux(c.Mux); err != nil {
		return err
	}
	if c.Limits.HandshakeTimeout.Std() <= 0 {
		return errors.New("limits.handshake_timeout must be positive")
	}
	if c.Limits.AuthRateLimit < 0 {
		return errors.New("limits.auth_rate_limit must not be negative")
	}
	if c.Limits.MaxRules <= 0 {
		return errors.New("limits.max_rules must be positive")
	}
	if c.Nginx.Enabled {
		if c.Nginx.SitesDir == "" || c.Nginx.EnabledDir == "" || c.Nginx.Webroot == "" || c.Nginx.CertsDir == "" || c.Nginx.CertbotBin == "" || c.Nginx.ReloadCmd == "" {
			return errors.New("nginx.sites_dir, enabled_dir, webroot, certs_dir, certbot_bin and reload_cmd are required when nginx.enabled is true")
		}
	}
	return nil
}

func validateMux(m MuxConfig) error {
	if m.AcceptBacklog <= 0 {
		return errors.New("mux.accept_backlog must be positive")
	}
	if m.KeepAliveInterval.Std() <= 0 {
		return errors.New("mux.keepalive_interval must be positive")
	}
	if m.ConnectionWriteTimeout.Std() <= 0 {
		return errors.New("mux.connection_write_timeout must be positive")
	}
	if m.MaxStreamWindow < 256*1024 || m.MaxStreamWindow > 16*1024*1024 {
		return fmt.Errorf("mux.max_stream_window must be between %d and %d, got %d", 256*1024, 16*1024*1024, m.MaxStreamWindow)
	}
	if m.StreamOpenTimeout.Std() <= 0 {
		return errors.New("mux.stream_open_timeout must be positive")
	}
	if m.StreamCloseTimeout.Std() <= 0 {
		return errors.New("mux.stream_close_timeout must be positive")
	}
	return nil
}

func validateAddr(addr, field string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s: invalid address %q: %w", field, addr, err)
	}
	if host == "" {
		return fmt.Errorf("%s: host must not be empty", field)
	}
	if port == "" || port == "0" {
		return fmt.Errorf("%s: port must not be empty or zero", field)
	}
	return nil
}

func loadYAML(path string, out any) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
