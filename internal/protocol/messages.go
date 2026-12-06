package protocol

const (
	TypeAuth    = "auth"
	TypeAuthOK  = "auth_ok"
	TypeAuthErr = "auth_err"
	TypeConnect = "connect"
)

type AuthRequest struct {
	V             int    `json:"v"`
	Type          string `json:"type"`
	ClientID      string `json:"client_id"`
	Token         string `json:"token"`
	ClientVersion string `json:"client_version,omitempty"`
}

type AuthResponse struct {
	V             int    `json:"v"`
	Type          string `json:"type"`
	ServerVersion string `json:"server_version,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	Error         string `json:"error,omitempty"`
}

type StreamHeader struct {
	V          int    `json:"v"`
	Type       string `json:"type"`
	Network    string `json:"network"`
	RuleID     string `json:"rule_id"`
	Target     string `json:"target"`
	RemoteAddr string `json:"remote_addr,omitempty"`
	ConnID     string `json:"conn_id,omitempty"`
}
