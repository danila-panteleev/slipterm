package sshtest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

type Options struct {
	Password              string
	AuthorizedKey         ssh.PublicKey
	OnlyKeyboardInteractive bool
}

type Server struct {
	Addr    string
	HostKey ssh.Signer
	ln      net.Listener
}

func Start(opts Options) (*Server, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	hostSigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ServerConfig{
		NoClientAuth: opts.Password == "" && opts.AuthorizedKey == nil,
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if opts.Password != "" && string(pass) == opts.Password {
				return nil, nil
			}
			return nil, fmt.Errorf("wrong password")
		},
		KeyboardInteractiveCallback: func(c ssh.ConnMetadata, client ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := client("auth", "", []string{"Password: "}, []bool{false})
			if err == nil && len(answers) == 1 && answers[0] == opts.Password {
				return nil, nil
			}
			return nil, fmt.Errorf("kbd-interactive failed")
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if opts.AuthorizedKey != nil && bytes.Equal(key.Marshal(), opts.AuthorizedKey.Marshal()) {
				return nil, nil
			}
			return nil, fmt.Errorf("key not authorized")
		},
	}
	if opts.OnlyKeyboardInteractive {
		cfg.PasswordCallback = nil
	}
	cfg.AddHostKey(hostSigner)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s := &Server{Addr: ln.Addr().String(), HostKey: hostSigner, ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go handleConn(nc, cfg)
		}
	}()
	return s, nil
}

func (s *Server) Port() int {
	_, p, _ := net.SplitHostPort(s.Addr)
	n := 0
	fmt.Sscanf(p, "%d", &n)
	return n
}

func (s *Server) Fingerprint() string {
	return ssh.FingerprintSHA256(s.HostKey.PublicKey())
}

func (s *Server) Close() {
	s.ln.Close()
}

func handleConn(nc net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		nc.Close()
		return
	}
	defer sconn.Close()
	go ssh.DiscardRequests(reqs)
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only session supported")
			continue
		}
		ch, requests, err := newCh.Accept()
		if err != nil {
			continue
		}
		go handleSession(ch, requests)
	}
}

func handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	var mu sync.Mutex
	var runningCmd *exec.Cmd

	killGroup := func(c *exec.Cmd) {
		if c != nil && c.Process != nil {
			_ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL)
			_ = c.Process.Kill()
		}
	}

	for req := range reqs {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			if req.WantReply {
				_ = req.Reply(true, nil)
			}
		case "shell":
			mu.Lock()
			cmd := exec.Command("sh")
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			pr, pw, _ := os.Pipe()
			cmd.Stdin = pr
			cmd.Stdout = &chanWriter{ch}
			cmd.Stderr = &chanWriter{ch}
			err := cmd.Start()
			_ = pr.Close()
			if err == nil {
				runningCmd = cmd
				go func() {
					_, _ = io.Copy(pw, ch)
					_ = pw.Close()
				}()
			}
			mu.Unlock()
			_ = req.Reply(err == nil, nil)
			if err == nil {
				go func(c *exec.Cmd) {
					_ = c.Wait()
					_ = pw.Close()
					sendExit(ch, 0)
					ch.Close()
				}(cmd)
			}
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			mu.Lock()
			cmd := exec.Command("sh", "-c", payload.Command)
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
			cmd.Stdout = &chanWriter{ch}
			cmd.Stderr = &chanWriter{ch}
			err := cmd.Start()
			runningCmd = cmd
			mu.Unlock()
			_ = req.Reply(err == nil, nil)
			if err == nil {
				go func(c *exec.Cmd) {
					err := c.Wait()
					code := 0
					if err != nil {
						if ee, ok := err.(interface{ ExitCode() int }); ok {
							code = ee.ExitCode()
						} else {
							code = 1
						}
					}
					sendExit(ch, code)
					ch.Close()
				}(cmd)
			}
		case "subsystem":
			// payload: uint32 len + string name
			var name string
			if len(req.Payload) >= 4 {
				l := binary.BigEndian.Uint32(req.Payload[:4])
				if int(l)+4 <= len(req.Payload) {
					name = string(req.Payload[4 : 4+l])
				}
			}
			if name == "sftp" {
				_ = req.Reply(true, nil)
				srv, err := sftp.NewServer(ch)
				if err == nil {
					_ = srv.Serve()
					_ = srv.Close()
				}
				ch.Close()
				return
			}
			_ = req.Reply(false, nil)
		default:
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
		}
	}
	// Channel closed by client: terminate child process group
	mu.Lock()
	if runningCmd != nil {
		killGroup(runningCmd)
	}
	mu.Unlock()
	time.Sleep(10 * time.Millisecond)
}

type chanWriter struct{ ch ssh.Channel }

func (w *chanWriter) Write(p []byte) (int, error) {
	return w.ch.Write(p)
}

func sendExit(ch ssh.Channel, code int) {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(code))
	_, _ = ch.SendRequest("exit-status", false, b)
}
