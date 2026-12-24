package store

import (
	"encoding/json"
	"time"
)

type Server struct {
	ID                 string    `json:"id"`
	Name               string    `json:"name"`
	Host               string    `json:"host"`
	Port               int       `json:"port"`
	Username           string    `json:"username"`
	AuthType           string    `json:"auth_type"`
	HostKeyFingerprint string    `json:"host_key_fingerprint"`
	CreatedAt          time.Time `json:"created_at"`

	PrivateKey  string `json:"-"`
	Passphrase  string `json:"-"`
	Password    string `json:"-"`
}

type ServerInput struct {
	Name        string `json:"name"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username"`
	AuthType    string `json:"auth_type"`
	PrivateKey  string `json:"private_key"`
	Passphrase  string `json:"passphrase"`
	Password    string `json:"password"`
}

func (in *ServerInput) Validate() error {
	if in.Port == 0 {
		in.Port = 22
	}
	if in.AuthType == "" {
		if in.PrivateKey != "" {
			in.AuthType = "key"
		} else {
			in.AuthType = "password"
		}
	}
	if in.Name == "" {
		in.Name = in.Host
	}
	return nil
}

type Project struct {
	ID         string    `json:"id"`
	ServerID   string    `json:"server_id"`
	Name       string    `json:"name"`
	RemotePath string    `json:"remote_path"`
	CreatedAt  time.Time `json:"created_at"`
}

type Session struct {
	ID            string            `json:"id"`
	ProjectID     string            `json:"project_id"`
	Title         string            `json:"title"`
	KimiSessionID string            `json:"kimi_session_id"`
	Mode          string            `json:"mode"`
	Model         string            `json:"model"`
	Harness       string            `json:"harness"`
	Options       map[string]string `json:"options"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

type Event struct {
	ID        int64           `json:"id"`
	SessionID string          `json:"session_id"`
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	UpdatedAt time.Time       `json:"updated_at"`
}
