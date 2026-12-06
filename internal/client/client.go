package client

import (
	"context"
	"crypto/tls"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"natunnel/internal/config"
	"natunnel/internal/muxutil"
	"natunnel/internal/protocol"
	"natunnel/internal/safego"
	"natunnel/internal/tlsutil"
	"natunnel/internal/version"
)

type Client struct {
	cfg    *config.ClientConfig
	logger *slog.Logger
	tlsCfg *tls.Config
}

func New(cfg *config.ClientConfig, logger *slog.Logger) (*Client, error) {
	c := &Client{cfg: cfg, logger: logger}
	if cfg.TLS.Enabled {
		tlsCfg, err := tlsutil.ClientConfig(cfg.TLS.CAFile, cfg.TLS.ServerName, cfg.TLS.InsecureSkipVerify)
		if err != nil {
			return nil, err
		}
		c.tlsCfg = tlsCfg
	}
	return c, nil
}

// Run keeps the client connected until ctx is cancelled, reconnecting with
// exponential backoff and jitter between attempts.
func (c *Client) Run(ctx context.Context) error {
	minInterval := c.cfg.Reconnect.MinInterval.Std()
	maxInterval := c.cfg.Reconnect.MaxInterval.Std()
	backoff := minInterval
	for {
		start := time.Now()
		err := c.connectOnce(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			c.logger.Warn("connection lost", "err", err)
		}
		if time.Since(start) >= c.cfg.Reconnect.StableAfter.Std() {
			backoff = minInterval
		}
		delay := jitter(backoff, c.cfg.Reconnect.Jitter)
		c.logger.Info("reconnecting", "delay", delay)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(delay):
		}
		backoff *= 2
		if backoff > maxInterval {
			backoff = maxInterval
		}
	}
}

func (c *Client) connectOnce(ctx context.Context) error {
	dialer := net.Dialer{
		Timeout:   c.cfg.Dial.Timeout.Std(),
		KeepAlive: c.cfg.Dial.KeepAlive.Std(),
	}
	raw, err := dialer.DialContext(ctx, "tcp", c.cfg.ServerAddr)
	if err != nil {
		return fmt.Errorf("dial server: %w", err)
	}
	defer raw.Close()
	var conn net.Conn = raw
	if c.tlsCfg != nil {
		tconn := tls.Client(raw, c.tlsCfg)
		hctx, cancel := context.WithTimeout(ctx, c.cfg.Limits.HandshakeTimeout.Std())
		err := tconn.HandshakeContext(hctx)
		cancel()
		if err != nil {
			return fmt.Errorf("tls handshake: %w", err)
		}
		conn = tconn
	}
	hsTimeout := c.cfg.Limits.HandshakeTimeout.Std()
	_ = conn.SetDeadline(time.Now().Add(hsTimeout))
	req := &protocol.AuthRequest{
		V:             protocol.Version,
		Type:          protocol.TypeAuth,
		ClientID:      c.cfg.ClientID,
		Token:         c.cfg.Token,
		ClientVersion: version.Version,
	}
	if err := protocol.WriteFrame(conn, req); err != nil {
		return fmt.Errorf("write auth request: %w", err)
	}
	var resp protocol.AuthResponse
	if err := protocol.ReadFrame(conn, &resp); err != nil {
		return fmt.Errorf("read auth response: %w", err)
	}
	if resp.V != protocol.Version || resp.Type != protocol.TypeAuthOK {
		return fmt.Errorf("auth failed: %s", resp.Error)
	}
	_ = conn.SetDeadline(time.Time{})

	session, err := yamux.Server(conn, muxutil.NewConfig(c.cfg.Mux, c.logger))
	if err != nil {
		return fmt.Errorf("yamux session: %w", err)
	}
	defer session.Close()
	c.logger.Info("connected to server", "addr", c.cfg.ServerAddr, "client_id", c.cfg.ClientID, "session", resp.SessionID)

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = session.Close()
		case <-done:
		}
	}()

	var active atomic.Int64
	for {
		stream, err := session.AcceptStream()
		if err != nil {
			return err
		}
		if maxStreams := c.cfg.Limits.MaxStreams; maxStreams > 0 && active.Load() >= int64(maxStreams) {
			c.logger.Warn("max streams reached, rejecting stream")
			_ = stream.Close()
			continue
		}
		active.Add(1)
		safego.Go(c.logger, func() {
			defer active.Add(-1)
			c.handleStream(stream)
		})
	}
}

func jitter(d time.Duration, factor float64) time.Duration {
	if factor <= 0 {
		return d
	}
	f := 1 + (rand.Float64()*2-1)*factor
	if f < 0.1 {
		f = 0.1
	}
	return time.Duration(float64(d) * f)
}
