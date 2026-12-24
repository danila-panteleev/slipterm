package sshexec

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func BuildCommandLine(command string, args []string, cwd string, env []string) string {
	var b strings.Builder
	if cwd != "" {
		b.WriteString("cd ")
		b.WriteString(shellQuote(cwd))
		b.WriteString(" && ")
	}
	for _, kv := range env {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) == 2 && isSafeEnvKey(parts[0]) {
			b.WriteString("export ")
			b.WriteString(parts[0])
			b.WriteString("=")
			b.WriteString(shellQuote(parts[1]))
			b.WriteString("; ")
		}
	}
	b.WriteString("exec ")
	b.WriteString(shellQuote(command))
	for _, a := range args {
		b.WriteByte(' ')
		b.WriteString(shellQuote(a))
	}
	return b.String()
}

func isSafeEnvKey(k string) bool {
	if k == "" {
		return false
	}
	for i, r := range k {
		if r == '_' || (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (i > 0 && r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}

type OutputBuffer struct {
	mu      sync.Mutex
	buf     []byte
	limit   int
	trunc   bool
	changed chan struct{}
}

func NewOutputBuffer(limit int) *OutputBuffer {
	if limit <= 0 {
		limit = 4 << 20
	}
	return &OutputBuffer{limit: limit, changed: make(chan struct{}, 1)}
}

func (b *OutputBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		drop := len(b.buf) - b.limit
		b.buf = b.buf[drop:]
		b.trunc = true
	}
	b.mu.Unlock()
	select {
	case b.changed <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (b *OutputBuffer) Snapshot() (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]byte, len(b.buf))
	copy(out, b.buf)
	return string(out), b.trunc
}

type RemoteProc struct {
	ID       string
	session  *ssh.Session
	buf      *OutputBuffer
	done     chan struct{}
	mu       sync.Mutex
	exitCode *int
	signal   string
	exited   bool
	startAt  time.Time
}

func StartRemoteProcess(ctx context.Context, client *ssh.Client, id, command string, args []string, cwd string, env []string, byteLimit int) (*RemoteProc, error) {
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	buf := NewOutputBuffer(byteLimit)
	sess.Stdout = buf
	sess.Stderr = buf

	p := &RemoteProc{
		ID:      id,
		session: sess,
		buf:     buf,
		done:    make(chan struct{}),
		startAt: time.Now(),
	}

	cmdLine := BuildCommandLine(command, args, cwd, env)
	err = sess.Start(cmdLine)
	if err != nil {
		sess.Close()
		return nil, err
	}

	go func() {
		err := sess.Wait()
		code := 0
		sig := ""
		if err != nil {
			if exitErr, ok := err.(*ssh.ExitError); ok {
				code = exitErr.ExitStatus()
				sig = exitErr.Signal()
			} else {
				code = 1
			}
		}
		p.mu.Lock()
		p.exited = true
		p.exitCode = &code
		p.signal = sig
		p.mu.Unlock()
		close(p.done)
	}()

	if ctx != nil && ctx.Done() != nil {
		go func() {
			<-ctx.Done()
			p.Kill()
		}()
	}

	return p, nil
}

func (p *RemoteProc) Output() (string, bool) {
	return p.buf.Snapshot()
}

func (p *RemoteProc) Exited() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exited
}

func (p *RemoteProc) ExitStatus() (exitCode *int, signal string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.exited {
		return nil, ""
	}
	code := 0
	if p.exitCode != nil {
		code = *p.exitCode
	}
	return &code, p.signal
}

func (p *RemoteProc) Wait(ctx context.Context) (int, string) {
	select {
	case <-p.done:
		code, sig := p.ExitStatus()
		if code != nil {
			return *code, sig
		}
		return 0, sig
	case <-ctx.Done():
		p.Kill()
		return 130, "SIGINT"
	}
}

func (p *RemoteProc) Kill() {
	p.mu.Lock()
	exited := p.exited
	p.mu.Unlock()
	if exited {
		return
	}
	_ = p.session.Signal(ssh.SIGKILL)
	_ = p.session.Close()
	select {
	case <-p.done:
	case <-time.After(2 * time.Second):
		p.mu.Lock()
		if !p.exited {
			code := 137
			p.exited = true
			p.exitCode = &code
			p.signal = "SIGKILL"
		}
		p.mu.Unlock()
		select {
		case <-p.done:
		default:
			close(p.done)
		}
	}
}

func (p *RemoteProc) Close() {
	p.session.Close()
}

func RunCommand(ctx context.Context, pool *Pool, serverID, script string, timeout time.Duration) (string, string, int, error) {
	client, err := pool.Get(ctx, serverID)
	if err != nil {
		return "", "", -1, err
	}
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	sess, err := client.NewSession()
	if err != nil {
		pool.Invalidate(serverID)
		return "", "", -1, err
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	type res struct{ err error }
	ch := make(chan res, 1)
	go func() { ch <- res{sess.Run(script)} }()

	select {
	case r := <-ch:
		code := 0
		if r.err != nil {
			if exitErr, ok := r.err.(*ssh.ExitError); ok {
				code = exitErr.ExitStatus()
			} else {
				code = -1
			}
		}
		return stdout.String(), stderr.String(), code, nil
	case <-cctx.Done():
		_ = sess.Signal(ssh.SIGKILL)
		sess.Close()
		return stdout.String(), stderr.String(), -1, fmt.Errorf("command timed out or cancelled: %w", cctx.Err())
	}
}
