package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"natunnel/internal/pipe"
	"natunnel/internal/protocol"
	"natunnel/internal/safego"
)

var ruleIDPattern = regexp.MustCompile(`^r_[0-9a-f]{16}$`)

var ErrRuleNotFound = errors.New("rule not found")

type ValidationError struct {
	Code string
	Msg  string
}

func (e *ValidationError) Error() string {
	return e.Msg
}

type RuleInput struct {
	Name        string
	ClientID    string
	PublicPort  int
	Target      string
	Domain      string
	AccessToken string
	Enabled     bool
}

type RuleView struct {
	Rule
	ClientName   string `json:"client_name"`
	ClientOnline bool   `json:"client_online"`
	Status       string `json:"status"`
	Error        string `json:"error"`
	CertStatus   string `json:"cert_status"`
	CertError    string `json:"cert_error"`
	AccessToken  string `json:"access_token"`
	ActiveConns  int64  `json:"active_conns"`
	TotalConns   uint64 `json:"total_conns"`
	BytesIn      uint64 `json:"bytes_in"`
	BytesOut     uint64 `json:"bytes_out"`
}

type RuleRuntime struct {
	manager *RuleManager
	rule    atomic.Pointer[Rule]
	// ln, bindErr, certStatus and certErr are guarded by manager.mu.
	ln         net.Listener
	bindErr    string
	certStatus string
	certErr    string
	closed     atomic.Bool
	stats      Stats
	conns      sync.Map
	connSeq    atomic.Uint64
}

type RuleManager struct {
	mu           sync.RWMutex
	rules        map[string]*RuleRuntime
	store        *Store
	reg          *Registry
	nginx        *NginxManager
	logger       *slog.Logger
	bindHost     string
	maxRules     int
	drainTimeout time.Duration
	listenFn     func(string) (net.Listener, error)
	lnWg         sync.WaitGroup
	connWg       sync.WaitGroup
}

func NewRuleManager(bindHost string, maxRules int, drainTimeout time.Duration, store *Store, reg *Registry, nginx *NginxManager, logger *slog.Logger) *RuleManager {
	return &RuleManager{
		rules:        make(map[string]*RuleRuntime),
		store:        store,
		reg:          reg,
		nginx:        nginx,
		logger:       logger,
		bindHost:     bindHost,
		maxRules:     maxRules,
		drainTimeout: drainTimeout,
		listenFn:     func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) },
	}
}

func (m *RuleManager) SetListenFunc(fn func(string) (net.Listener, error)) {
	m.listenFn = fn
}

// Load restores rules and starts listeners for enabled rules.
// Bind failures are non-fatal: they surface as status "error" in the dashboard.
func (m *RuleManager) Load(rules []Rule) error {
	seenID := make(map[string]struct{}, len(rules))
	seenPort := make(map[int]string, len(rules))
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rules {
		if err := validateStoredRule(r); err != nil {
			return fmt.Errorf("data file rule %s: %w", r.ID, err)
		}
		if _, dup := seenID[r.ID]; dup {
			return fmt.Errorf("data file: duplicate rule id %s", r.ID)
		}
		seenID[r.ID] = struct{}{}
		if name, dup := seenPort[r.PublicPort]; dup {
			return fmt.Errorf("data file: rules %q and %q both use port %d", name, r.Name, r.PublicPort)
		}
		seenPort[r.PublicPort] = r.Name
		if _, ok := m.reg.Def(r.ClientID); !ok {
			return fmt.Errorf("data file: rule %s references unknown client %q", r.ID, r.ClientID)
		}
		rt := &RuleRuntime{manager: m}
		rule := r
		rt.rule.Store(&rule)
		m.rules[r.ID] = rt
	}
	for _, rt := range m.rules {
		rule := rt.rule.Load()
		if !rule.Enabled {
			continue
		}
		ln, err := m.listenFn(m.listenAddrFor(rule))
		if err != nil {
			rt.bindErr = fmt.Sprintf("无法监听端口 %d：%v", rule.PublicPort, err)
			m.logger.Warn("rule listener bind failed", "rule", rule.ID, "port", rule.PublicPort, "err", err)
			continue
		}
		rt.ln = ln
		rt.startAccept(ln)
		if rule.Domain != "" && m.nginx != nil {
			go m.syncDomain(rt, "")
		}
	}
	return nil
}

func (m *RuleManager) List() []RuleView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	views := make([]RuleView, 0, len(m.rules))
	for _, rt := range m.rules {
		views = append(views, rt.viewLocked())
	}
	sort.Slice(views, func(i, j int) bool {
		if views[i].PublicPort != views[j].PublicPort {
			return views[i].PublicPort < views[j].PublicPort
		}
		return views[i].ID < views[j].ID
	})
	return views
}

func (m *RuleManager) Get(id string) (RuleView, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt, ok := m.rules[id]
	if !ok {
		return RuleView{}, false
	}
	return rt.viewLocked(), true
}

// ClientRuleCount returns how many rules reference the given client.
func (m *RuleManager) ClientRuleCount(clientID string) int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n := 0
	for _, rt := range m.rules {
		if r := rt.rule.Load(); r != nil && r.ClientID == clientID {
			n++
		}
	}
	return n
}

func (m *RuleManager) Create(in RuleInput) (RuleView, error) {
	if err := m.validateInput(in); err != nil {
		return RuleView{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.rules) >= m.maxRules {
		return RuleView{}, &ValidationError{Code: "invalid_rule", Msg: fmt.Sprintf("规则数量已达上限（%d）", m.maxRules)}
	}
	for _, rt := range m.rules {
		if r := rt.rule.Load(); r != nil && r.PublicPort == in.PublicPort {
			return RuleView{}, &ValidationError{Code: "port_in_use", Msg: fmt.Sprintf("端口 %d 已被规则「%s」占用", in.PublicPort, r.Name)}
		}
	}
	now := time.Now()
	rule := &Rule{
		ID:          newRuleID(),
		Name:        strings.TrimSpace(in.Name),
		ClientID:    in.ClientID,
		PublicPort:  in.PublicPort,
		Target:      strings.TrimSpace(in.Target),
		Protocol:    "tcp",
		Domain:      strings.ToLower(strings.TrimSpace(in.Domain)),
		AccessToken: strings.TrimSpace(in.AccessToken),
		Enabled:     in.Enabled,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	rt := &RuleRuntime{manager: m}
	rt.rule.Store(rule)
	var ln net.Listener
	if rule.Enabled {
		var err error
		ln, err = m.listenFn(m.listenAddrFor(rule))
		if err != nil {
			return RuleView{}, &ValidationError{Code: "port_in_use", Msg: fmt.Sprintf("无法监听端口 %d：%v", rule.PublicPort, err)}
		}
		rt.ln = ln
	}
	m.rules[rule.ID] = rt
	if err := m.store.Update(func(d *dataFile) { d.Rules = m.snapshotLocked() }); err != nil {
		delete(m.rules, rule.ID)
		if ln != nil {
			_ = ln.Close()
		}
		return RuleView{}, fmt.Errorf("保存数据失败：%w", err)
	}
	if ln != nil {
		rt.startAccept(ln)
		if rule.Domain != "" && m.nginx != nil {
			go m.syncDomain(rt, "")
		}
	}
	return rt.viewLocked(), nil
}

func (m *RuleManager) Update(id string, in RuleInput) (RuleView, error) {
	if err := m.validateInput(in); err != nil {
		return RuleView{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.rules[id]
	if !ok {
		return RuleView{}, ErrRuleNotFound
	}
	old := rt.rule.Load()
	updated := *old
	updated.Name = strings.TrimSpace(in.Name)
	updated.ClientID = in.ClientID
	updated.PublicPort = in.PublicPort
	updated.Target = strings.TrimSpace(in.Target)
	updated.Domain = strings.ToLower(strings.TrimSpace(in.Domain))
	updated.AccessToken = strings.TrimSpace(in.AccessToken)
	updated.Enabled = in.Enabled
	updated.UpdatedAt = time.Now()
	for _, other := range m.rules {
		if other == rt {
			continue
		}
		if r := other.rule.Load(); r != nil && r.PublicPort == updated.PublicPort {
			return RuleView{}, &ValidationError{Code: "port_in_use", Msg: fmt.Sprintf("端口 %d 已被规则「%s」占用", updated.PublicPort, r.Name)}
		}
	}
	addrChanged := (old.Domain == "") != (updated.Domain == "")
	var newLn net.Listener
	needListen := updated.Enabled && (!old.Enabled || old.PublicPort != updated.PublicPort || rt.ln == nil || addrChanged)
	if needListen {
		// 同一端口仅监听地址变化（绑定/解绑域名）时，先释放旧监听再绑定新地址
		released := false
		if rt.ln != nil && old.PublicPort == updated.PublicPort && addrChanged {
			_ = rt.ln.Close()
			rt.ln = nil
			released = true
		}
		ln, err := m.listenFn(m.listenAddrFor(&updated))
		if err != nil {
			if released && old.Enabled {
				if restored, rerr := m.listenFn(m.listenAddrFor(old)); rerr == nil {
					rt.ln = restored
					rt.startAccept(restored)
				}
			}
			return RuleView{}, &ValidationError{Code: "port_in_use", Msg: fmt.Sprintf("无法监听端口 %d：%v", updated.PublicPort, err)}
		}
		newLn = ln
	}
	rt.rule.Store(&updated)
	if err := m.store.Update(func(d *dataFile) { d.Rules = m.snapshotLocked() }); err != nil {
		rt.rule.Store(old)
		if newLn != nil {
			_ = newLn.Close()
		}
		return RuleView{}, fmt.Errorf("保存数据失败：%w", err)
	}
	oldLn := rt.ln
	switch {
	case !updated.Enabled:
		rt.ln = nil
		rt.bindErr = ""
		if oldLn != nil {
			_ = oldLn.Close()
		}
		rt.closeConns()
	case newLn != nil:
		rt.ln = newLn
		rt.bindErr = ""
		rt.closed.Store(false)
		if oldLn != nil {
			_ = oldLn.Close()
		}
		rt.startAccept(newLn)
	default:
		rt.bindErr = ""
		rt.closed.Store(false)
	}
	if m.nginx != nil && (old.Domain != updated.Domain || old.Enabled != updated.Enabled || old.AccessToken != updated.AccessToken || rt.certStatus == "error") {
		go m.syncDomain(rt, old.Domain)
	}
	return rt.viewLocked(), nil
}

func (m *RuleManager) Delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt, ok := m.rules[id]
	if !ok {
		return ErrRuleNotFound
	}
	delete(m.rules, id)
	if err := m.store.Update(func(d *dataFile) { d.Rules = m.snapshotLocked() }); err != nil {
		m.rules[id] = rt
		return fmt.Errorf("保存数据失败：%w", err)
	}
	if ln := rt.ln; ln != nil {
		rt.ln = nil
		_ = ln.Close()
	}
	rt.closeConns()
	if rule := rt.rule.Load(); rule.Domain != "" && m.nginx != nil {
		domain := rule.Domain
		go func() {
			if err := m.nginx.RemoveSite(domain); err != nil {
				m.logger.Warn("remove nginx site failed", "domain", domain, "err", err)
			}
		}()
	}
	return nil
}

func (m *RuleManager) Shutdown() {
	m.mu.Lock()
	runtimes := make([]*RuleRuntime, 0, len(m.rules))
	for _, rt := range m.rules {
		runtimes = append(runtimes, rt)
		if rt.ln != nil {
			_ = rt.ln.Close()
			rt.ln = nil
		}
	}
	m.mu.Unlock()
	m.lnWg.Wait()
	if m.drainTimeout > 0 {
		deadline := time.Now().Add(m.drainTimeout)
		for time.Now().Before(deadline) {
			active := int64(0)
			for _, rt := range runtimes {
				active += rt.stats.activeConns.Load()
			}
			if active == 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	for _, rt := range runtimes {
		rt.closeConns()
	}
	m.connWg.Wait()
}

func (m *RuleManager) validateInput(in RuleInput) error {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return &ValidationError{Code: "invalid_rule", Msg: "规则名称不能为空"}
	}
	if utf8.RuneCountInString(name) > 64 {
		return &ValidationError{Code: "invalid_rule", Msg: "规则名称最长 64 个字符"}
	}
	for _, r := range name {
		if !unicode.IsPrint(r) {
			return &ValidationError{Code: "invalid_rule", Msg: "规则名称包含不可打印字符"}
		}
	}
	if _, ok := m.reg.Def(in.ClientID); !ok {
		return &ValidationError{Code: "client_not_found", Msg: fmt.Sprintf("客户端 %q 未配置", in.ClientID)}
	}
	if in.PublicPort < 1 || in.PublicPort > 65535 {
		return &ValidationError{Code: "invalid_rule", Msg: "出口端口必须在 1-65535 之间"}
	}
	if err := validateTarget(in.Target); err != nil {
		return err
	}
	if in.Domain != "" && !domainPattern.MatchString(strings.ToLower(in.Domain)) {
		return &ValidationError{Code: "invalid_rule", Msg: "域名格式不正确，例如 app.example.com"}
	}
	if in.AccessToken != "" && len(in.AccessToken) < 16 {
		return &ValidationError{Code: "invalid_rule", Msg: "访问密钥至少 16 个字符"}
	}
	return nil
}

func (m *RuleManager) snapshotLocked() []Rule {
	rules := make([]Rule, 0, len(m.rules))
	for _, rt := range m.rules {
		if r := rt.rule.Load(); r != nil {
			rules = append(rules, *r)
		}
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].ID < rules[j].ID })
	return rules
}

// listenAddrFor returns the listen address: domain-bound rules listen on
// localhost only (accessed through nginx), others on the public bind address.
func (m *RuleManager) listenAddrFor(rule *Rule) string {
	host := m.bindHost
	if rule.Domain != "" {
		host = "127.0.0.1"
	}
	return net.JoinHostPort(host, strconv.Itoa(rule.PublicPort))
}

func (rt *RuleRuntime) startAccept(ln net.Listener) {
	m := rt.manager
	m.lnWg.Add(1)
	go func() {
		defer m.lnWg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				if errors.Is(err, net.ErrClosed) {
					return
				}
				m.logger.Warn("rule accept failed", "err", err)
				select {
				case <-time.After(100 * time.Millisecond):
				}
				continue
			}
			m.connWg.Add(1)
			safego.Go(m.logger, func() {
				defer m.connWg.Done()
				rt.handleConn(conn)
			})
		}
	}()
}

func (rt *RuleRuntime) handleConn(conn net.Conn) {
	m := rt.manager
	rt.stats.activeConns.Add(1)
	defer rt.stats.activeConns.Add(-1)
	defer conn.Close()
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(30 * time.Second)
	}
	rule := rt.rule.Load()
	if rule == nil || !rule.Enabled {
		return
	}
	rt.stats.totalConns.Add(1)
	connID := fmt.Sprintf("c_%016x", rt.connSeq.Add(1))
	rt.conns.Store(connID, conn)
	defer rt.conns.Delete(connID)
	if rt.closed.Load() {
		return
	}
	cs, ok := m.reg.Get(rule.ClientID)
	if !ok {
		m.logger.Warn("client offline, rejecting visitor", "rule", rule.ID, "client", rule.ClientID)
		return
	}
	stream, err := cs.Session().OpenStream()
	if err != nil {
		m.logger.Warn("open stream failed", "rule", rule.ID, "client", rule.ClientID, "err", err)
		return
	}
	defer stream.Close()
	cs.ActiveStreams.Add(1)
	defer cs.ActiveStreams.Add(-1)
	hdr := &protocol.StreamHeader{
		V:          protocol.Version,
		Type:       protocol.TypeConnect,
		Network:    "tcp",
		RuleID:     rule.ID,
		Target:     rule.Target,
		RemoteAddr: conn.RemoteAddr().String(),
		ConnID:     connID,
	}
	if err := protocol.WriteFrame(stream, hdr); err != nil {
		m.logger.Warn("write stream header failed", "rule", rule.ID, "err", err)
		return
	}
	m.logger.Debug("tunnel established", "rule", rule.ID, "client", rule.ClientID, "target", rule.Target, "remote", hdr.RemoteAddr)
	pipe.Pipe(conn, stream, &rt.stats.bytesIn, &rt.stats.bytesOut)
}

func (rt *RuleRuntime) closeConns() {
	rt.closed.Store(true)
	rt.conns.Range(func(k, v any) bool {
		rt.conns.Delete(k)
		if c, ok := v.(net.Conn); ok {
			_ = c.Close()
		}
		return true
	})
}

// viewLocked must be called with manager.mu held (read or write).
func (rt *RuleRuntime) viewLocked() RuleView {
	rule := rt.rule.Load()
	v := RuleView{Rule: *rule}
	snap := rt.stats.Snapshot()
	v.ActiveConns = snap.ActiveConns
	v.TotalConns = snap.TotalConns
	v.BytesIn = snap.BytesIn
	v.BytesOut = snap.BytesOut
	switch {
	case !rule.Enabled:
		v.Status = "disabled"
	case rt.bindErr != "":
		v.Status = "error"
		v.Error = rt.bindErr
	case rt.ln != nil:
		v.Status = "listening"
	default:
		v.Status = "error"
		v.Error = "监听未建立"
	}
	name, online := rt.manager.reg.Lookup(rule.ClientID)
	v.ClientName = name
	v.ClientOnline = online
	v.CertStatus = rt.certStatus
	v.CertError = rt.certErr
	v.AccessToken = rule.AccessToken
	if v.CertStatus == "" {
		v.CertStatus = "none"
	}
	return v
}

func (m *RuleManager) syncDomain(rt *RuleRuntime, oldDomain string) {
	m.mu.Lock()
	rule := rt.rule.Load()
	m.mu.Unlock()
	if oldDomain != "" && (rule.Domain != oldDomain || !rule.Enabled) {
		if err := m.nginx.RemoveSite(oldDomain); err != nil {
			m.logger.Warn("remove nginx site failed", "domain", oldDomain, "err", err)
		}
	}
	if !rule.Enabled || rule.Domain == "" {
		m.setCert(rt, "none", "")
		return
	}
	m.setCert(rt, "pending", "")
	err := m.nginx.SyncSite(rule.Domain, rule.PublicPort, rule.AccessToken)
	if err != nil {
		m.logger.Warn("sync nginx site failed, retrying", "domain", rule.Domain, "err", err)
		time.Sleep(3 * time.Second)
		err = m.nginx.SyncSite(rule.Domain, rule.PublicPort, rule.AccessToken)
	}
	if err != nil {
		m.logger.Warn("sync nginx site failed", "domain", rule.Domain, "err", err)
		m.setCert(rt, "error", err.Error())
		return
	}
	m.setCert(rt, "active", "")
	m.logger.Info("domain bound", "domain", rule.Domain, "port", rule.PublicPort)
}

func (m *RuleManager) setCert(rt *RuleRuntime, status, msg string) {
	m.mu.Lock()
	rt.certStatus = status
	rt.certErr = msg
	m.mu.Unlock()
}

func validateTarget(target string) error {
	target = strings.TrimSpace(target)
	if target == "" {
		return &ValidationError{Code: "invalid_rule", Msg: "目标地址不能为空"}
	}
	if len(target) > 255 {
		return &ValidationError{Code: "invalid_rule", Msg: "目标地址过长"}
	}
	host, portStr, err := net.SplitHostPort(target)
	if err != nil || host == "" {
		return &ValidationError{Code: "invalid_rule", Msg: "目标地址格式应为 host:port，例如 127.0.0.1:81"}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return &ValidationError{Code: "invalid_rule", Msg: "目标地址端口必须在 1-65535 之间"}
	}
	return nil
}

func validateStoredRule(r Rule) error {
	if !ruleIDPattern.MatchString(r.ID) {
		return fmt.Errorf("invalid rule id %q", r.ID)
	}
	if strings.TrimSpace(r.Name) == "" || utf8.RuneCountInString(r.Name) > 64 {
		return errors.New("invalid rule name")
	}
	if r.PublicPort < 1 || r.PublicPort > 65535 {
		return errors.New("invalid public_port")
	}
	if r.Protocol != "tcp" {
		return errors.New("invalid protocol")
	}
	if r.Domain != "" && !domainPattern.MatchString(r.Domain) {
		return fmt.Errorf("invalid domain %q", r.Domain)
	}
	return validateTarget(r.Target)
}

func newRuleID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "r_" + hex.EncodeToString(b[:])
}
