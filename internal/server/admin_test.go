package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"natunnel/internal/config"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	cfg := config.DefaultServerConfig()
	cfg.Server.DataFile = filepath.Join(t.TempDir(), "data.json")
	cfg.Auth.AdminPassword = "secret"
	cfg.Auth.SessionTTL = config.Duration(time.Hour)
	cfg.Auth.LoginRateLimit = 0
	cfg.Clients = []config.ClientDef{{ID: "c1", Name: "Client 1", Token: "0123456789abcdef"}}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := New(&cfg, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.rules.Shutdown)
	return s
}

func TestAdminAuthAndCRUD(t *testing.T) {
	s := newTestServer(t)
	ts := httptest.NewServer(s.adminMux())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	httpClient := ts.Client()
	httpClient.Jar = jar

	resp, err := httpClient.Get(ts.URL + "/api/rules")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthorized status = %d", resp.StatusCode)
	}

	loginResp, err := httpClient.Post(ts.URL+"/api/login", "text/plain", strings.NewReader(`{"password":"secret"}`))
	if err != nil {
		t.Fatal(err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("content-type status = %d", loginResp.StatusCode)
	}

	req, _ := http.NewRequest("POST", ts.URL+"/api/login", strings.NewReader(`{"password":"wrong"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong password status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("POST", ts.URL+"/api/login", strings.NewReader(`{"password":"secret"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("POST", ts.URL+"/api/rules", strings.NewReader(`{"name":"web","client_id":"c1","public_port":18080,"target":"127.0.0.1:81","enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rule RuleView
	if err := json.NewDecoder(resp.Body).Decode(&rule); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d", resp.StatusCode)
	}
	if rule.Status != "disabled" || rule.Protocol != "tcp" || rule.ID == "" {
		t.Fatalf("rule = %+v", rule)
	}

	req, _ = http.NewRequest("POST", ts.URL+"/api/rules", strings.NewReader(`{"name":"web2","client_id":"c1","public_port":18080,"target":"127.0.0.1:82"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var errBody struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&errBody)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || errBody.Error.Code != "port_in_use" {
		t.Fatalf("duplicate status = %d code = %s", resp.StatusCode, errBody.Error.Code)
	}

	req, _ = http.NewRequest("PUT", ts.URL+"/api/rules/"+rule.ID, strings.NewReader(`{"name":"web-renamed","client_id":"c1","public_port":18080,"target":"127.0.0.1:82","enabled":false}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("DELETE", ts.URL+"/api/rules/"+rule.ID, nil)
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("DELETE", ts.URL+"/api/rules/"+rule.ID, nil)
	req.Header.Set("Content-Type", "application/json")
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing rule status = %d", resp.StatusCode)
	}

	req, _ = http.NewRequest("GET", ts.URL+"/api/overview", nil)
	resp, err = httpClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var overview struct {
		Totals struct {
			ClientsTotal int `json:"clients_total"`
		} `json:"totals"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&overview); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || overview.Totals.ClientsTotal != 1 {
		t.Fatalf("overview status = %d total = %d", resp.StatusCode, overview.Totals.ClientsTotal)
	}
}

func TestAdminClientCRUDAndPassword(t *testing.T) {
	s := newTestServer(t)
	ts := httptest.NewServer(s.adminMux())
	defer ts.Close()
	jar, _ := cookiejar.New(nil)
	httpClient := ts.Client()
	httpClient.Jar = jar

	doJSON := func(method, path, body string) (*http.Response, string) {
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, ts.URL+path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(data)
	}
	login := func(password string) int {
		resp, _ := doJSON("POST", "/api/login", `{"password":"`+password+`"}`)
		return resp.StatusCode
	}
	if code := login("secret"); code != http.StatusOK {
		t.Fatalf("login = %d", code)
	}

	resp, body := doJSON("POST", "/api/clients", `{"id":"c2","name":"Client 2"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create client = %d %s", resp.StatusCode, body)
	}
	var created ClientView
	if err := json.Unmarshal([]byte(body), &created); err != nil {
		t.Fatal(err)
	}
	if len(created.Token) != 48 {
		t.Fatalf("token = %q", created.Token)
	}

	resp, _ = doJSON("POST", "/api/clients", `{"id":"c2","name":"dup"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("duplicate = %d", resp.StatusCode)
	}

	resp, body = doJSON("PUT", "/api/clients/c2", `{"name":"Renamed"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update = %d %s", resp.StatusCode, body)
	}

	resp, body = doJSON("POST", "/api/clients/c2/rotate-token", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rotate = %d %s", resp.StatusCode, body)
	}
	var rotated ClientView
	if err := json.Unmarshal([]byte(body), &rotated); err != nil {
		t.Fatal(err)
	}
	if rotated.Token == created.Token {
		t.Fatal("token not rotated")
	}

	resp, _ = doJSON("DELETE", "/api/clients/c2", `{}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete = %d", resp.StatusCode)
	}

	resp, _ = doJSON("POST", "/api/password", `{"current_password":"wrong","new_password":"new-password-1"}`)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong current = %d", resp.StatusCode)
	}
	resp, _ = doJSON("POST", "/api/password", `{"current_password":"secret","new_password":"short"}`)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("short new = %d", resp.StatusCode)
	}
	resp, _ = doJSON("POST", "/api/password", `{"current_password":"secret","new_password":"new-password-1"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("change password = %d", resp.StatusCode)
	}
	if code := login("secret"); code != http.StatusUnauthorized {
		t.Fatalf("old password login = %d", code)
	}
	if code := login("new-password-1"); code != http.StatusOK {
		t.Fatalf("new password login = %d", code)
	}

	resp, body = doJSON("GET", "/api/system", "")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("system = %d %s", resp.StatusCode, body)
	}
	var sys SystemSnapshot
	if err := json.Unmarshal([]byte(body), &sys); err != nil {
		t.Fatalf("system json: %v", err)
	}
	if sys.Server.Version == "" || sys.Disk.Path == "" {
		t.Fatalf("system snapshot: %+v", sys)
	}
}
