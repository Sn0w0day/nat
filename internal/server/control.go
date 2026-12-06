package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"time"

	"github.com/hashicorp/yamux"

	"natunnel/internal/muxutil"
	"natunnel/internal/protocol"
	"natunnel/internal/safego"
	"natunnel/internal/version"
)

const maxConcurrentHandshakes = 256

func (s *Server) serveControl(ctx context.Context, ln net.Listener) error {
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.logger.Warn("control accept failed", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(100 * time.Millisecond):
			}
			continue
		}
		select {
		case s.handshakeSem <- struct{}{}:
		case <-ctx.Done():
			_ = conn.Close()
			return nil
		}
		safego.Go(s.logger, func() {
			defer func() { <-s.handshakeSem }()
			s.handleControlConn(conn)
		})
	}
}

func (s *Server) handleControlConn(raw net.Conn) {
	defer raw.Close()
	ip := hostOfAddr(raw.RemoteAddr().String())
	if s.authLimit.Blocked(ip) {
		s.logger.Warn("control auth rate limited", "remote", ip)
		return
	}
	conn := raw
	if s.tlsCfg != nil {
		tconn := tls.Server(raw, s.tlsCfg)
		hctx, cancel := context.WithTimeout(context.Background(), s.cfg.Limits.HandshakeTimeout.Std())
		err := tconn.HandshakeContext(hctx)
		cancel()
		if err != nil {
			s.logger.Debug("tls handshake failed", "remote", raw.RemoteAddr(), "err", err)
			return
		}
		conn = tconn
	}
	hsTimeout := s.cfg.Limits.HandshakeTimeout.Std()
	_ = conn.SetDeadline(time.Now().Add(hsTimeout))
	var req protocol.AuthRequest
	if err := protocol.ReadFrame(conn, &req); err != nil {
		s.logger.Debug("read auth frame failed", "remote", conn.RemoteAddr(), "err", err)
		return
	}
	def, ok := s.reg.Def(req.ClientID)
	authed := ok && req.V == protocol.Version && req.Type == protocol.TypeAuth && tokenEqual(def.Token, req.Token)
	if !authed {
		s.authLimit.Record(ip)
		_ = protocol.WriteFrame(conn, &protocol.AuthResponse{
			V:     protocol.Version,
			Type:  protocol.TypeAuthErr,
			Error: "invalid client_id or token",
		})
		s.logger.Warn("client auth failed", "remote", conn.RemoteAddr(), "client_id", req.ClientID)
		return
	}
	resp := &protocol.AuthResponse{
		V:             protocol.Version,
		Type:          protocol.TypeAuthOK,
		ServerVersion: version.Version,
		SessionID:     fmt.Sprintf("s_%016x", s.sessionSeq.Add(1)),
	}
	if err := protocol.WriteFrame(conn, resp); err != nil {
		s.logger.Debug("write auth response failed", "remote", conn.RemoteAddr(), "err", err)
		return
	}
	_ = conn.SetDeadline(time.Time{})
	session, err := yamux.Client(conn, muxutil.NewConfig(s.cfg.Mux, s.logger))
	if err != nil {
		s.logger.Warn("yamux session failed", "client", req.ClientID, "err", err)
		return
	}
	cs := NewClientSession(def, session, conn.RemoteAddr().String(), req.ClientVersion)
	if old := s.reg.Register(cs); old != nil {
		s.logger.Info("replacing existing session", "client", cs.ID)
		_ = old.Close()
	}
	s.logger.Info("client connected", "client", cs.ID, "remote", cs.RemoteAddr, "version", req.ClientVersion)
	defer func() {
		s.reg.Unregister(cs)
		_ = session.Close()
		s.logger.Info("client disconnected", "client", cs.ID)
	}()
	<-session.CloseChan()
}

func tokenEqual(a, b string) bool {
	ah := sha256.Sum256([]byte(a))
	bh := sha256.Sum256([]byte(b))
	return hmac.Equal(ah[:], bh[:])
}
