package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"natunnel/internal/client"
	"natunnel/internal/config"
	"natunnel/internal/server"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func waitFor(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

type stack struct {
	adminURL     string
	publicURL    string
	controlAddr  string
	targetAddr   string
	httpClient   *http.Client
	ctx          context.Context
	cancel       func()
	clientCancel func()
	serverErr    chan error
	client       *client.Client
	logger       *slog.Logger
}

func (s *stack) restartClient() {
	ctx, cancel := context.WithCancel(s.ctx)
	s.clientCancel = cancel
	go s.client.Run(ctx)
}

// startStack runs a target server, natunnel server and natunnel client, and
// creates one rule publicURL -> target.
func startStack(t *testing.T, targetHandler http.HandlerFunc) *stack {
	t.Helper()
	target := httptest.NewServer(targetHandler)
	t.Cleanup(target.Close)

	controlPort := freePort(t)
	adminPort := freePort(t)
	publicPort := freePort(t)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	serverCfg := config.DefaultServerConfig()
	serverCfg.Server.ControlAddr = fmt.Sprintf("127.0.0.1:%d", controlPort)
	serverCfg.Server.AdminAddr = fmt.Sprintf("127.0.0.1:%d", adminPort)
	serverCfg.Server.PublicBindAddr = "127.0.0.1"
	serverCfg.Server.DataFile = filepath.Join(t.TempDir(), "data.json")
	serverCfg.Auth.AdminPassword = "test-password"
	serverCfg.Auth.LoginRateLimit = 0
	serverCfg.Clients = []config.ClientDef{{ID: "home-nas", Name: "Home NAS", Token: "0123456789abcdef-token"}}
	srv, err := server.New(&serverCfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	serverErr := make(chan error, 1)
	go func() { serverErr <- srv.Run(ctx) }()

	adminURL := fmt.Sprintf("http://127.0.0.1:%d", adminPort)
	waitFor(t, 5*time.Second, "admin", func() bool {
		resp, err := http.Get(adminURL + "/api/healthz")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	clientCfg := config.DefaultClientConfig()
	clientCfg.ServerAddr = fmt.Sprintf("127.0.0.1:%d", controlPort)
	clientCfg.ClientID = "home-nas"
	clientCfg.Token = "0123456789abcdef-token"
	c, err := client.New(&clientCfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	clientCtx, clientCancel := context.WithCancel(ctx)
	go c.Run(clientCtx)

	jar, _ := cookiejar.New(nil)
	httpClient := &http.Client{Jar: jar, Timeout: 10 * time.Second}

	s := &stack{
		adminURL:     adminURL,
		publicURL:    fmt.Sprintf("http://127.0.0.1:%d", publicPort),
		controlAddr:  fmt.Sprintf("127.0.0.1:%d", controlPort),
		targetAddr:   target.Listener.Addr().String(),
		httpClient:   httpClient,
		ctx:          ctx,
		cancel:       cancel,
		clientCancel: clientCancel,
		serverErr:    serverErr,
		client:       c,
		logger:       logger,
	}

	resp, err := s.doJSON("POST", "/api/login", `{"password":"test-password"}`)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}

	waitFor(t, 10*time.Second, "client online", func() bool {
		resp, err := s.doJSON("GET", "/api/clients", "")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		var body struct {
			Clients []struct {
				ID     string `json:"id"`
				Online bool   `json:"online"`
			} `json:"clients"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			return false
		}
		for _, cl := range body.Clients {
			if cl.ID == "home-nas" && cl.Online {
				return true
			}
		}
		return false
	})

	createBody := fmt.Sprintf(`{"name":"web","client_id":"home-nas","public_port":%d,"target":"%s","enabled":true}`, publicPort, target.Listener.Addr().String())
	resp, err = s.doJSON("POST", "/api/rules", createBody)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule status = %d", resp.StatusCode)
	}
	t.Cleanup(func() {
		s.clientCancel()
		s.cancel()
		select {
		case <-s.serverErr:
		case <-time.After(10 * time.Second):
		}
	})
	return s
}

func (s *stack) doJSON(method, path, body string) (*http.Response, error) {
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, s.adminURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return s.httpClient.Do(req)
}

func (s *stack) clientOnline() (bool, error) {
	resp, err := s.doJSON("GET", "/api/clients", "")
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	var body struct {
		Clients []struct {
			ID     string `json:"id"`
			Online bool   `json:"online"`
		} `json:"clients"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return false, err
	}
	for _, cl := range body.Clients {
		if cl.ID == "home-nas" {
			return cl.Online, nil
		}
	}
	return false, nil
}

func TestEndToEnd(t *testing.T) {
	s := startStack(t, func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Echo", "1")
		fmt.Fprintf(w, "hello from target, body=%d bytes", len(body))
	})

	waitFor(t, 10*time.Second, "tunnel", func() bool {
		resp, err := http.Get(s.publicURL + "/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), "hello from target")
	})

	postResp, err := http.Post(s.publicURL+"/", "application/octet-stream", strings.NewReader(strings.Repeat("x", 1<<20)))
	if err != nil {
		t.Fatal(err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || !strings.Contains(string(postBody), "body=1048576 bytes") {
		t.Fatalf("post status = %d body = %q", postResp.StatusCode, string(postBody))
	}

	var overview struct {
		Totals struct {
			ActiveConns int64  `json:"active_conns"`
			TotalConns  uint64 `json:"total_conns"`
			BytesIn     uint64 `json:"bytes_in"`
			BytesOut    uint64 `json:"bytes_out"`
		} `json:"totals"`
	}
	waitFor(t, 5*time.Second, "stats", func() bool {
		resp, err := s.doJSON("GET", "/api/overview", "")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&overview); err != nil {
			return false
		}
		return overview.Totals.TotalConns >= 1 && overview.Totals.BytesIn > 0 && overview.Totals.BytesOut > 0
	})

	// 客户端断开后自动重连
	s.clientCancel()
	waitFor(t, 10*time.Second, "client offline", func() bool {
		online, err := s.clientOnline()
		return err == nil && !online
	})
	s.restartClient()
	waitFor(t, 10*time.Second, "client back online", func() bool {
		online, err := s.clientOnline()
		return err == nil && online
	})
	waitFor(t, 10*time.Second, "tunnel after reconnect", func() bool {
		resp, err := http.Get(s.publicURL + "/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		body, _ := io.ReadAll(resp.Body)
		return strings.Contains(string(body), "hello from target")
	})
}

func TestConcurrentLoad(t *testing.T) {
	s := startStack(t, func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		fmt.Fprint(w, "ok")
	})

	waitFor(t, 10*time.Second, "tunnel", func() bool {
		resp, err := http.Get(s.publicURL + "/")
		if err != nil {
			return false
		}
		resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	const requests = 300
	const parallel = 50
	client := &http.Client{Timeout: 30 * time.Second}
	var wg sync.WaitGroup
	var failures atomic.Int64
	sem := make(chan struct{}, parallel)
	for i := 0; i < requests; i++ {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			resp, err := client.Post(s.publicURL+"/", "application/octet-stream", strings.NewReader(strings.Repeat("y", 64*1024)))
			if err != nil {
				failures.Add(1)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				failures.Add(1)
			}
		}()
	}
	wg.Wait()
	if n := failures.Load(); n != 0 {
		t.Fatalf("%d/%d concurrent requests failed", n, requests)
	}
	client.CloseIdleConnections()

	var overview struct {
		Totals struct {
			ActiveConns int64  `json:"active_conns"`
			TotalConns  uint64 `json:"total_conns"`
			BytesIn     uint64 `json:"bytes_in"`
		} `json:"totals"`
	}
	waitFor(t, 10*time.Second, "stats settled", func() bool {
		resp, err := s.doJSON("GET", "/api/overview", "")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		if err := json.NewDecoder(resp.Body).Decode(&overview); err != nil {
			return false
		}
		return overview.Totals.ActiveConns == 0 && overview.Totals.TotalConns >= 1
	})
	if overview.Totals.BytesIn < requests*64*1024 {
		t.Fatalf("bytes_in = %d", overview.Totals.BytesIn)
	}
}

func TestDynamicClientTunnel(t *testing.T) {
	s := startStack(t, func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "dynamic-ok")
	})

	resp, err := s.doJSON("POST", "/api/clients", `{"id":"c2","name":"Client 2"}`)
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated || len(created.Token) != 48 {
		t.Fatalf("create client status = %d token = %q", resp.StatusCode, created.Token)
	}

	publicPort := freePort(t)
	ruleBody := fmt.Sprintf(`{"name":"dyn","client_id":"c2","public_port":%d,"target":"%s","enabled":true}`, publicPort, s.targetAddr)
	resp, err = s.doJSON("POST", "/api/rules", ruleBody)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create rule status = %d", resp.StatusCode)
	}

	cfg := config.DefaultClientConfig()
	cfg.ServerAddr = s.controlAddr
	cfg.ClientID = "c2"
	cfg.Token = created.Token
	c2, err := client.New(&cfg, s.logger)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	go c2.Run(ctx)

	publicURL := fmt.Sprintf("http://127.0.0.1:%d", publicPort)
	waitFor(t, 10*time.Second, "dynamic client tunnel", func() bool {
		resp, err := http.Get(publicURL + "/")
		if err != nil {
			return false
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode == http.StatusOK && strings.Contains(string(body), "dynamic-ok")
	})
}
