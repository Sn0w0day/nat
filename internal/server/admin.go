package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"natunnel/internal/version"
)

func (s *Server) adminMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/login", requireJSON(s.handleLogin))
	mux.HandleFunc("POST /api/logout", s.handleLogout)
	mux.HandleFunc("GET /api/session", s.handleSession)
	mux.HandleFunc("GET /api/healthz", s.handleHealthz)
	mux.HandleFunc("GET /api/overview", s.requireAuth(s.handleOverview))
	mux.HandleFunc("GET /api/system", s.requireAuth(s.handleSystem))
	mux.HandleFunc("GET /api/rules", s.requireAuth(s.handleListRules))
	mux.HandleFunc("POST /api/rules", s.requireAuth(requireJSON(s.handleCreateRule)))
	mux.HandleFunc("PUT /api/rules/{id}", s.requireAuth(requireJSON(s.handleUpdateRule)))
	mux.HandleFunc("DELETE /api/rules/{id}", s.requireAuth(requireJSON(s.handleDeleteRule)))
	mux.HandleFunc("GET /api/clients", s.requireAuth(s.handleListClients))
	mux.HandleFunc("POST /api/clients", s.requireAuth(requireJSON(s.handleCreateClient)))
	mux.HandleFunc("PUT /api/clients/{id}", s.requireAuth(requireJSON(s.handleUpdateClient)))
	mux.HandleFunc("POST /api/clients/{id}/rotate-token", s.requireAuth(requireJSON(s.handleRotateClientToken)))
	mux.HandleFunc("DELETE /api/clients/{id}", s.requireAuth(requireJSON(s.handleDeleteClient)))
	mux.HandleFunc("POST /api/password", s.requireAuth(requireJSON(s.handleChangePassword)))
	mux.Handle("GET /", s.webHandler())
	return mux
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := s.auth.CheckRequest(r); !ok {
			writeError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录已过期")
			return
		}
		next(w, r)
	}
}

// requireJSON enforces a JSON content type and same-origin requests for mutations.
func requireJSON(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeError(w, http.StatusUnsupportedMediaType, "invalid_request", "请求内容类型必须为 application/json")
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || u.Host != r.Host {
				writeError(w, http.StatusForbidden, "invalid_request", "跨站请求被拒绝")
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !s.auth.limiter.Allow(s.auth.ClientIP(r)) {
		writeError(w, http.StatusTooManyRequests, "rate_limited", "尝试次数过多，请稍后再试")
		return
	}
	var req struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	if !s.auth.VerifyPassword(req.Password) {
		s.logger.Warn("admin login failed", "remote", s.auth.ClientIP(r))
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "密码错误")
		return
	}
	exp, err := s.auth.IssueCookie(w)
	if err != nil {
		s.logger.Error("issue session cookie failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
		return
	}
	s.logger.Info("admin login succeeded", "remote", s.auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_at": exp.UTC()})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.auth.ClearCookie(w)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	exp, ok := s.auth.CheckRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthorized", "未登录或登录已过期")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expires_at": exp.UTC()})
}

func (s *Server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	clients := s.reg.List()
	rules := s.rules.List()
	var clientsOnline, rulesListening, activeConns int64
	var bytesIn, bytesOut, totalConns uint64
	for _, c := range clients {
		if c.Online {
			clientsOnline++
		}
	}
	for _, ru := range rules {
		if ru.Status == "listening" {
			rulesListening++
		}
		activeConns += ru.ActiveConns
		totalConns += ru.TotalConns
		bytesIn += ru.BytesIn
		bytesOut += ru.BytesOut
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"server": map[string]any{
			"version":          version.Version,
			"uptime_seconds":   int64(time.Since(s.startTime).Seconds()),
			"control_addr":     s.cfg.Server.ControlAddr,
			"public_bind_addr": s.cfg.Server.PublicBindAddr,
		},
		"clients": clients,
		"rules":   rules,
		"totals": map[string]any{
			"clients_total":   len(clients),
			"clients_online":  clientsOnline,
			"rules_total":     len(rules),
			"rules_listening": rulesListening,
			"active_conns":    activeConns,
			"total_conns":     totalConns,
			"bytes_in":        bytesIn,
			"bytes_out":       bytesOut,
		},
	})
}

func (s *Server) handleListRules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"rules": s.rules.List()})
}

func (s *Server) handleListClients(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"clients": s.reg.List()})
}

type ruleRequest struct {
	Name        string `json:"name"`
	ClientID    string `json:"client_id"`
	PublicPort  int    `json:"public_port"`
	Target      string `json:"target"`
	Domain      string `json:"domain"`
	AccessToken string `json:"access_token"`
	Enabled     *bool  `json:"enabled"`
}

func (r *ruleRequest) input() RuleInput {
	enabled := true
	if r.Enabled != nil {
		enabled = *r.Enabled
	}
	return RuleInput{
		Name:        r.Name,
		ClientID:    r.ClientID,
		PublicPort:  r.PublicPort,
		Target:      r.Target,
		Domain:      r.Domain,
		AccessToken: r.AccessToken,
		Enabled:     enabled,
	}
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	var req ruleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	view, err := s.rules.Create(req.input())
	if err != nil {
		s.writeRuleError(w, err)
		return
	}
	s.logger.Info("rule created", "rule", view.ID, "port", view.PublicPort, "target", view.Target)
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleUpdateRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req ruleRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	view, err := s.rules.Update(id, req.input())
	if err != nil {
		s.writeRuleError(w, err)
		return
	}
	s.logger.Info("rule updated", "rule", view.ID, "port", view.PublicPort, "target", view.Target, "enabled", view.Enabled)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.rules.Delete(id); err != nil {
		s.writeRuleError(w, err)
		return
	}
	s.logger.Info("rule deleted", "rule", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) writeRuleError(w http.ResponseWriter, err error) {
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		status := http.StatusBadRequest
		if ve.Code == "port_in_use" {
			status = http.StatusConflict
		}
		writeError(w, status, ve.Code, ve.Msg)
	case errors.Is(err, ErrRuleNotFound):
		writeError(w, http.StatusNotFound, "rule_not_found", "规则不存在")
	default:
		s.logger.Error("rule operation failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
	}
}

type clientRequest struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Token string `json:"token"`
}

func (s *Server) handleCreateClient(w http.ResponseWriter, r *http.Request) {
	var req clientRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	view, err := s.clients.Create(ClientInput{ID: req.ID, Name: req.Name, Token: req.Token})
	if err != nil {
		s.writeClientError(w, err)
		return
	}
	s.logger.Info("client created", "client", view.ID)
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleUpdateClient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req clientRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	view, err := s.clients.Update(id, ClientInput{Name: req.Name, Token: req.Token})
	if err != nil {
		s.writeClientError(w, err)
		return
	}
	s.logger.Info("client updated", "client", id)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleRotateClientToken(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	view, err := s.clients.RotateToken(id)
	if err != nil {
		s.writeClientError(w, err)
		return
	}
	s.logger.Info("client token rotated", "client", id)
	writeJSON(w, http.StatusOK, view)
}

func (s *Server) handleDeleteClient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.clients.Delete(id); err != nil {
		s.writeClientError(w, err)
		return
	}
	s.logger.Info("client deleted", "client", id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) writeClientError(w http.ResponseWriter, err error) {
	var ve *ValidationError
	switch {
	case errors.As(err, &ve):
		status := http.StatusBadRequest
		if ve.Code == "client_exists" || ve.Code == "client_in_use" {
			status = http.StatusConflict
		}
		writeError(w, status, ve.Code, ve.Msg)
	case errors.Is(err, ErrClientNotFound):
		writeError(w, http.StatusNotFound, "client_not_found", "客户端不存在")
	default:
		s.logger.Error("client operation failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
	}
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_request", "请求格式错误")
		return
	}
	if !s.auth.VerifyPassword(req.CurrentPassword) {
		writeError(w, http.StatusUnauthorized, "invalid_credentials", "当前密码错误")
		return
	}
	if len(req.NewPassword) < 8 {
		writeError(w, http.StatusBadRequest, "invalid_password", "新密码至少 8 个字符")
		return
	}
	if len(req.NewPassword) > 128 {
		writeError(w, http.StatusBadRequest, "invalid_password", "新密码过长")
		return
	}
	hash, err := HashPassword(req.NewPassword)
	if err != nil {
		s.logger.Error("hash password failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "服务器内部错误")
		return
	}
	if err := s.store.Update(func(d *dataFile) { d.Settings = &Settings{AdminPasswordHash: hash} }); err != nil {
		s.logger.Error("save password failed", "err", err)
		writeError(w, http.StatusInternalServerError, "internal", "保存密码失败")
		return
	}
	s.auth.SetPasswordHash(hash)
	s.logger.Info("admin password changed", "remote", s.auth.ClientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.systemSnapshot())
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	return json.NewDecoder(r.Body).Decode(v)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{"code": code, "message": msg},
	})
}
