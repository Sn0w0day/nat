package config

import (
	"errors"
	"fmt"
	"time"
)

type ClientTLS struct {
	Enabled            bool   `yaml:"enabled"`
	InsecureSkipVerify bool   `yaml:"insecure_skip_verify"`
	CAFile             string `yaml:"ca_file"`
	ServerName         string `yaml:"server_name"`
}

type ReconnectConfig struct {
	MinInterval Duration `yaml:"min_interval"`
	MaxInterval Duration `yaml:"max_interval"`
	Jitter      float64  `yaml:"jitter"`
	StableAfter Duration `yaml:"stable_after"`
}

type DialConfig struct {
	Timeout   Duration `yaml:"timeout"`
	KeepAlive Duration `yaml:"keepalive"`
}

type ClientLimits struct {
	HandshakeTimeout Duration `yaml:"handshake_timeout"`
	MaxStreams       int      `yaml:"max_streams"`
}

type ClientConfig struct {
	ServerAddr     string          `yaml:"server_addr"`
	ClientID       string          `yaml:"client_id"`
	Token          string          `yaml:"token"`
	LogLevel       string          `yaml:"log_level"`
	TLS            ClientTLS       `yaml:"tls"`
	Reconnect      ReconnectConfig `yaml:"reconnect"`
	Dial           DialConfig      `yaml:"dial"`
	Mux            MuxConfig       `yaml:"mux"`
	Limits         ClientLimits    `yaml:"limits"`
	AllowedTargets []string        `yaml:"allowed_targets"`
}

func DefaultClientConfig() ClientConfig {
	return ClientConfig{
		LogLevel: "info",
		Reconnect: ReconnectConfig{
			MinInterval: Duration(time.Second),
			MaxInterval: Duration(30 * time.Second),
			Jitter:      0.2,
			StableAfter: Duration(30 * time.Second),
		},
		Dial: DialConfig{
			Timeout:   Duration(5 * time.Second),
			KeepAlive: Duration(30 * time.Second),
		},
		Mux: DefaultMuxConfig(),
		Limits: ClientLimits{
			HandshakeTimeout: Duration(10 * time.Second),
			MaxStreams:       512,
		},
	}
}

func LoadClient(path string) (*ClientConfig, error) {
	cfg := DefaultClientConfig()
	if err := loadYAML(path, &cfg); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	return &cfg, nil
}

func (c *ClientConfig) Validate() error {
	if err := validateAddr(c.ServerAddr, "server_addr"); err != nil {
		return err
	}
	if !clientIDPattern.MatchString(c.ClientID) {
		return fmt.Errorf("client_id %q must match %s", c.ClientID, clientIDPattern)
	}
	if len(c.Token) < 16 {
		return errors.New("token must be at least 16 bytes")
	}
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log_level must be debug|info|warn|error, got %q", c.LogLevel)
	}
	if c.Reconnect.MinInterval.Std() <= 0 {
		return errors.New("reconnect.min_interval must be positive")
	}
	if c.Reconnect.MaxInterval.Std() < c.Reconnect.MinInterval.Std() {
		return errors.New("reconnect.max_interval must be >= reconnect.min_interval")
	}
	if c.Reconnect.Jitter < 0 || c.Reconnect.Jitter > 1 {
		return errors.New("reconnect.jitter must be between 0 and 1")
	}
	if c.Reconnect.StableAfter.Std() <= 0 {
		return errors.New("reconnect.stable_after must be positive")
	}
	if c.Dial.Timeout.Std() <= 0 {
		return errors.New("dial.timeout must be positive")
	}
	if c.Dial.KeepAlive.Std() <= 0 {
		return errors.New("dial.keepalive must be positive")
	}
	if err := validateMux(c.Mux); err != nil {
		return err
	}
	if c.Limits.HandshakeTimeout.Std() <= 0 {
		return errors.New("limits.handshake_timeout must be positive")
	}
	if c.Limits.MaxStreams < 0 {
		return errors.New("limits.max_streams must not be negative")
	}
	for i, t := range c.AllowedTargets {
		if err := validateAddr(t, fmt.Sprintf("allowed_targets[%d]", i)); err != nil {
			return err
		}
	}
	return nil
}
