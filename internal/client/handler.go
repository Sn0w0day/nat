package client

import (
	"net"
	"sync/atomic"
	"time"

	"github.com/hashicorp/yamux"

	"natunnel/internal/pipe"
	"natunnel/internal/protocol"
)

func (c *Client) handleStream(stream *yamux.Stream) {
	defer stream.Close()
	hsTimeout := c.cfg.Limits.HandshakeTimeout.Std()
	_ = stream.SetReadDeadline(time.Now().Add(hsTimeout))
	var hdr protocol.StreamHeader
	if err := protocol.ReadFrame(stream, &hdr); err != nil {
		c.logger.Debug("read stream header failed", "err", err)
		return
	}
	_ = stream.SetReadDeadline(time.Time{})
	if hdr.V != protocol.Version || hdr.Type != protocol.TypeConnect || hdr.Network != "tcp" || hdr.Target == "" {
		c.logger.Warn("invalid stream header", "type", hdr.Type, "network", hdr.Network, "target", hdr.Target)
		return
	}
	if !c.targetAllowed(hdr.Target) {
		c.logger.Warn("target not allowed", "target", hdr.Target)
		return
	}
	target, err := net.DialTimeout("tcp", hdr.Target, c.cfg.Dial.Timeout.Std())
	if err != nil {
		c.logger.Warn("dial target failed", "target", hdr.Target, "err", err)
		return
	}
	defer target.Close()
	if tcp, ok := target.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(c.cfg.Dial.KeepAlive.Std())
	}
	c.logger.Debug("tunnel established", "target", hdr.Target, "rule", hdr.RuleID, "remote", hdr.RemoteAddr)
	var in, out atomic.Uint64
	pipe.Pipe(stream, target, &in, &out)
}

func (c *Client) targetAllowed(target string) bool {
	if len(c.cfg.AllowedTargets) == 0 {
		return true
	}
	for _, t := range c.cfg.AllowedTargets {
		if t == target {
			return true
		}
	}
	return false
}
