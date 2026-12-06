package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"unicode/utf8"

	"natunnel/internal/config"
)

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

var ErrClientNotFound = errors.New("client not found")

type ClientInput struct {
	ID    string
	Name  string
	Token string
}

type ClientManager struct {
	store  *Store
	reg    *Registry
	rules  *RuleManager
	logger *slog.Logger
}

func NewClientManager(store *Store, reg *Registry, rules *RuleManager, logger *slog.Logger) *ClientManager {
	return &ClientManager{store: store, reg: reg, rules: rules, logger: logger}
}

func (m *ClientManager) Create(in ClientInput) (ClientView, error) {
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = newClientID()
	}
	if !clientIDPattern.MatchString(id) {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "客户端 ID 只能包含字母、数字、_ 和 -，长度 1-64"}
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "显示名称不能为空"}
	}
	if utf8.RuneCountInString(name) > 64 {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "显示名称最长 64 个字符"}
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		token = newClientToken()
	}
	if len(token) < 16 {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "Token 至少 16 个字符"}
	}
	def := config.ClientDef{ID: id, Name: name, Token: token}
	if err := m.reg.Add(def); err != nil {
		return ClientView{}, &ValidationError{Code: "client_exists", Msg: fmt.Sprintf("客户端 ID %q 已存在", id)}
	}
	if err := m.persist(); err != nil {
		_, _ = m.reg.Remove(id)
		return ClientView{}, fmt.Errorf("保存数据失败：%w", err)
	}
	m.logger.Info("client created", "client", id)
	view, _ := m.reg.View(id)
	return view, nil
}

func (m *ClientManager) Update(id string, in ClientInput) (ClientView, error) {
	old, ok := m.reg.Def(id)
	if !ok {
		return ClientView{}, ErrClientNotFound
	}
	def := old
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "显示名称不能为空"}
	}
	if utf8.RuneCountInString(name) > 64 {
		return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "显示名称最长 64 个字符"}
	}
	def.Name = name
	if token := strings.TrimSpace(in.Token); token != "" {
		if len(token) < 16 {
			return ClientView{}, &ValidationError{Code: "invalid_client", Msg: "Token 至少 16 个字符"}
		}
		def.Token = token
	}
	if _, ok := m.reg.Update(def); !ok {
		return ClientView{}, ErrClientNotFound
	}
	if err := m.persist(); err != nil {
		_, _ = m.reg.Update(old)
		return ClientView{}, fmt.Errorf("保存数据失败：%w", err)
	}
	m.logger.Info("client updated", "client", id)
	view, _ := m.reg.View(id)
	return view, nil
}

func (m *ClientManager) RotateToken(id string) (ClientView, error) {
	old, ok := m.reg.Def(id)
	if !ok {
		return ClientView{}, ErrClientNotFound
	}
	def := old
	def.Token = newClientToken()
	if _, ok := m.reg.Update(def); !ok {
		return ClientView{}, ErrClientNotFound
	}
	if err := m.persist(); err != nil {
		_, _ = m.reg.Update(old)
		return ClientView{}, fmt.Errorf("保存数据失败：%w", err)
	}
	m.logger.Info("client token rotated", "client", id)
	view, _ := m.reg.View(id)
	return view, nil
}

func (m *ClientManager) Delete(id string) error {
	old, ok := m.reg.Def(id)
	if !ok {
		return ErrClientNotFound
	}
	if n := m.rules.ClientRuleCount(id); n > 0 {
		return &ValidationError{Code: "client_in_use", Msg: fmt.Sprintf("该客户端还有 %d 条映射规则，请先删除规则", n)}
	}
	session, ok := m.reg.Remove(id)
	if !ok {
		return ErrClientNotFound
	}
	if err := m.persist(); err != nil {
		_ = m.reg.Add(old)
		return fmt.Errorf("保存数据失败：%w", err)
	}
	if session != nil {
		_ = session.Close()
	}
	m.logger.Info("client deleted", "client", id)
	return nil
}

func (m *ClientManager) persist() error {
	return m.store.Update(func(d *dataFile) { d.Clients = m.reg.Defs() })
}

func newClientToken() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func newClientID() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return "c_" + hex.EncodeToString(b[:])
}
