package muxutil

import (
	"log/slog"
	"strings"

	"github.com/hashicorp/yamux"

	"natunnel/internal/config"
)

func NewConfig(m config.MuxConfig, logger *slog.Logger) *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.AcceptBacklog = m.AcceptBacklog
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = m.KeepAliveInterval.Std()
	cfg.ConnectionWriteTimeout = m.ConnectionWriteTimeout.Std()
	cfg.MaxStreamWindowSize = m.MaxStreamWindow
	cfg.StreamOpenTimeout = m.StreamOpenTimeout.Std()
	cfg.StreamCloseTimeout = m.StreamCloseTimeout.Std()
	cfg.LogOutput = &slogWriter{logger: logger}
	return cfg
}

type slogWriter struct {
	logger *slog.Logger
}

func (w *slogWriter) Write(p []byte) (int, error) {
	w.logger.Debug("yamux", "msg", strings.TrimSpace(string(p)))
	return len(p), nil
}
