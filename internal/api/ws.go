package api

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"slipterm/internal/sshexec"
)

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var writeMu sync.Mutex
	writeMsg := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 15*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageText, data)
	}

	events, unsubscribe := s.mgr.Subscribe(2048)
	defer unsubscribe()

	go func() {
		for ev := range events {
			if err := writeMsg(ev); err != nil {
				cancel()
				return
			}
		}
	}()

	_ = writeMsg(map[string]any{"type": "hello"})

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var msg struct {
			Type      string `json:"type"`
			SessionID string `json:"session_id"`
			Text      string `json:"text"`
			Content   string `json:"content"`
			ConfigID  string `json:"config_id"`
			Value     string `json:"value"`
			Mode      string `json:"mode"`
			RequestID string `json:"request_id"`
			OptionID  string `json:"option_id"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			_ = writeMsg(map[string]any{"type": "error", "error": "invalid json message"})
			continue
		}
		switch msg.Type {
		case "send":
			text := msg.Text
			if text == "" {
				text = msg.Content
			}
			if text == "" || msg.SessionID == "" {
				continue
			}
			sid := msg.SessionID
			go func() {
				if err := s.mgr.Send(sid, text); err != nil {
					_ = writeMsg(map[string]any{"type": "send_error", "session_id": sid, "error": err.Error()})
				}
			}()
		case "cancel":
			if msg.SessionID != "" {
				_ = s.mgr.Cancel(msg.SessionID)
			}
		case "set_config":
			sid, cid, val := msg.SessionID, msg.ConfigID, msg.Value
			go func() {
				if err := s.mgr.SetSessionConfig(ctx, sid, cid, val); err != nil {
					log.Printf("set_config failed: %v", err)
				}
			}()
		case "set_mode":
			sid, mode := msg.SessionID, msg.Mode
			go func() {
				if err := s.mgr.SetSessionConfig(ctx, sid, "mode", mode); err != nil {
					log.Printf("set_mode failed: %v", err)
				}
			}()
		case "permission_response":
			_ = s.mgr.RespondPermission(msg.RequestID, msg.OptionID)
		}
	}
}

func (s *Server) handleTerminalWS(w http.ResponseWriter, r *http.Request) {
	serverID := r.URL.Query().Get("server_id")
	if serverID == "" {
		http.Error(w, "server_id required", http.StatusBadRequest)
		return
	}
	cwd := r.URL.Query().Get("cwd")
	if pid := r.URL.Query().Get("project_id"); pid != "" && cwd == "" {
		if p, err := s.st.GetProject(pid); err == nil {
			cwd = p.RemotePath
		}
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "bye")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cli, err := s.pool.Get(ctx, serverID)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n\x1b[31mSSH connect error: "+err.Error()+"\x1b[0m\r\n"))
		return
	}

	pty, err := sshexec.StartPTY(cli, cwd, 80, 24)
	if err != nil {
		_ = conn.Write(ctx, websocket.MessageText, []byte("\r\n\x1b[31mPTY error: "+err.Error()+"\x1b[0m\r\n"))
		return
	}
	defer pty.Close()

	var writeMu sync.Mutex
	writeOutput := func(b []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		wctx, wcancel := context.WithTimeout(ctx, 15*time.Second)
		defer wcancel()
		return conn.Write(wctx, websocket.MessageBinary, b)
	}

	go func() {
		buf := make([]byte, 32*1024)
		for {
			n, err := pty.Read(buf)
			if n > 0 {
				cp := append([]byte(nil), buf[:n]...)
				if writeOutput(cp) != nil {
					cancel()
					return
				}
			}
			if err != nil {
				cancel()
				return
			}
		}
	}()

	go func() {
		<-pty.Done()
		_ = conn.Close(websocket.StatusNormalClosure, "terminal closed")
	}()

	for {
		typ, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageText {
			var ctl struct {
				Type string `json:"type"`
				Data string `json:"data"`
				Cols uint32 `json:"cols"`
				Rows uint32 `json:"rows"`
			}
			if err := json.Unmarshal(data, &ctl); err == nil && ctl.Type != "" {
				switch ctl.Type {
				case "input":
					if _, err := pty.Write([]byte(ctl.Data)); err != nil {
						return
					}
				case "resize":
					_ = pty.Resize(ctl.Cols, ctl.Rows)
				}
				continue
			}
		}
		if _, err := pty.Write(data); err != nil {
			return
		}
	}
}
