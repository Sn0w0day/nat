package server

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"natunnel/internal/config"
	"natunnel/internal/tlsutil"
	"natunnel/internal/version"
)

type Server struct {
	cfg          *config.ServerConfig
	logger       *slog.Logger
	reg          *Registry
	rules        *RuleManager
	clients      *ClientManager
	store        *Store
	auth         *AdminAuth
	admin        *http.Server
	tlsCfg       *tls.Config
	handshakeSem chan struct{}
	authLimit    *rateLimiter
	startTime    time.Time
	sessionSeq   atomic.Uint64
}

func New(cfg *config.ServerConfig, logger *slog.Logger) (*Server, error) {
	var tlsCfg *tls.Config
	if cfg.TLS.Enabled {
		var err error
		tlsCfg, err = tlsutil.ServerConfig(cfg.TLS.CertFile, cfg.TLS.KeyFile)
		if err != nil {
			return nil, err
		}
	}
	store := NewStore(cfg.Server.DataFile)
	data, err := store.Load()
	if err != nil {
		return nil, err
	}
	clients := data.Clients
	if clients == nil {
		// 首次启动（或旧数据文件）时从 server.yaml 导入客户端列表。
		clients = cfg.Clients
		if err := store.Update(func(d *dataFile) { d.Clients = clients }); err != nil {
			return nil, fmt.Errorf("save initial clients: %w", err)
		}
	}
	for _, cl := range clients {
		if !clientIDPattern.MatchString(cl.ID) || cl.Name == "" || len(cl.Token) < 16 {
			return nil, fmt.Errorf("data file: invalid client %q", cl.ID)
		}
	}
	auth := NewAdminAuth(cfg.Auth)
	if data.Settings != nil && data.Settings.AdminPasswordHash != "" {
		auth.SetPasswordHash(data.Settings.AdminPasswordHash)
	}
	s := &Server{
		cfg:          cfg,
		logger:       logger,
		reg:          NewRegistry(clients),
		store:        store,
		auth:         auth,
		tlsCfg:       tlsCfg,
		handshakeSem: make(chan struct{}, maxConcurrentHandshakes),
		authLimit:    newRateLimiter(cfg.Limits.AuthRateLimit, time.Minute),
		startTime:    time.Now(),
	}
	var nginx *NginxManager
	if cfg.Nginx.Enabled {
		nginx = NewNginxManager(cfg.Nginx, logger)
		logger.Info("nginx integration enabled", "sites", cfg.Nginx.SitesDir, "certs", cfg.Nginx.CertsDir)
	}
	s.rules = NewRuleManager(cfg.Server.PublicBindAddr, cfg.Limits.MaxRules, cfg.Server.DrainTimeout.Std(), store, s.reg, nginx, logger)
	if err := s.rules.Load(data.Rules); err != nil {
		return nil, err
	}
	s.clients = NewClientManager(store, s.reg, s.rules, logger)
	s.admin = &http.Server{
		Handler:           securityHeaders(s.adminMux()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s, nil
}

func (s *Server) Run(ctx context.Context) error {
	adminLn, err := net.Listen("tcp", s.cfg.Server.AdminAddr)
	if err != nil {
		s.rules.Shutdown()
		return fmt.Errorf("listen admin: %w", err)
	}
	controlLn, err := net.Listen("tcp", s.cfg.Server.ControlAddr)
	if err != nil {
		_ = adminLn.Close()
		s.rules.Shutdown()
		return fmt.Errorf("listen control: %w", err)
	}
	s.logger.Info("admin dashboard started", "addr", adminLn.Addr().String(), "url", "http://"+adminLn.Addr().String()+"/")
	s.logger.Info("control listener started", "addr", controlLn.Addr().String())
	s.logger.Info("server started", "version", version.Version)

	errCh := make(chan error, 2)
	go func() { errCh <- s.serveControl(ctx, controlLn) }()
	go func() {
		if err := s.admin.Serve(adminLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	var runErr error
	select {
	case <-ctx.Done():
	case runErr = <-errCh:
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), s.cfg.Server.ShutdownTimeout.Std())
	defer cancel()
	// 先关闭控制监听拒绝新客户端，再等待后台请求与规则连接收尾。
	_ = controlLn.Close()
	_ = s.admin.Shutdown(shutdownCtx)
	s.rules.Shutdown()
	s.reg.CloseAll()
	return runErr
}
