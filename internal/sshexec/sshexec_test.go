package sshexec

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"slipterm/internal/sshexec/sshtest"
)

func TestSSHKeyPasswordExecSFTPTerminals(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authorizedPub, _ := ssh.NewPublicKey(pub)
	pemBlock, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	var keyBuf bytes.Buffer
	if err := pem.Encode(&keyBuf, pemBlock); err != nil {
		t.Fatal(err)
	}

	ts, err := sshtest.Start(sshtest.Options{Password: "pass123", AuthorizedKey: authorizedPub})
	if err != nil {
		t.Fatal(err)
	}
	defer ts.Close()

	tmp := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Password auth (and keyboard-interactive fallback)
	cliPW, fp, err := Dial(ctx, Credentials{Host: "127.0.0.1", Port: ts.Port(), Username: "tester", AuthType: "password", Password: "pass123"}, nil)
	if err != nil {
		t.Fatalf("password dial: %v", err)
	}
	cliPW.Close()
	if fp != ts.Fingerprint() {
		t.Fatalf("fingerprint mismatch: got %s want %s", fp, ts.Fingerprint())
	}

	// Wrong password must fail
	_, _, err = Dial(ctx, Credentials{Host: "127.0.0.1", Port: ts.Port(), Username: "tester", AuthType: "password", Password: "wrong"}, nil)
	if err == nil {
		t.Fatal("expected auth failure with wrong password")
	}

	// Keyboard-interactive-only server (PAM-style password prompt)
	tsKbd, err := sshtest.Start(sshtest.Options{Password: "kbd-secret-9", OnlyKeyboardInteractive: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tsKbd.Close()
	kbdCli, _, err := Dial(ctx, Credentials{Host: "127.0.0.1", Port: tsKbd.Port(), Username: "tester", AuthType: "password", Password: "kbd-secret-9"}, nil)
	if err != nil {
		t.Fatalf("keyboard-interactive auth failed: %v", err)
	}
	kbdCli.Close()
	if _, _, err := Dial(ctx, Credentials{Host: "127.0.0.1", Port: tsKbd.Port(), Username: "tester", AuthType: "password", Password: "bad"}, nil); err == nil {
		t.Fatal("expected keyboard-interactive failure with bad password")
	}

	// 2. Key auth
	cliKey, _, err := Dial(ctx, Credentials{Host: "127.0.0.1", Port: ts.Port(), Username: "tester", AuthType: "key", PrivateKey: keyBuf.String()}, nil)
	if err != nil {
		t.Fatalf("key dial: %v", err)
	}
	cliKey.Close()

	// 3. TOFU mismatch detection
	_, _, err = Dial(ctx, Credentials{Host: "127.0.0.1", Port: ts.Port(), Username: "tester", AuthType: "password", Password: "pass123", HostKeyFingerprint: "SHA256:bogus"}, nil)
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected fingerprint mismatch error, got %v", err)
	}

	pool := NewPool(func(string) (Credentials, error) {
		return Credentials{Host: "127.0.0.1", Port: ts.Port(), Username: "tester", AuthType: "password", Password: "pass123"}, nil
	}, nil)
	defer pool.Close()

	// Exec with cwd + exit code
	sub := filepath.Join(tmp, "work")
	os.MkdirAll(sub, 0o755)
	cli, _ := pool.Get(ctx, "srv1")
	proc, err := StartRemoteProcess(ctx, cli, "t1", "sh", []string{"-c", "pwd; echo hi-out; echo err-out >&2; exit 7"}, sub, nil, 1024)
	if err != nil {
		t.Fatalf("start remote proc: %v", err)
	}
	code, _ := proc.Wait(ctx)
	out, _ := proc.Output()
	if code != 7 || !strings.Contains(out, sub) || !strings.Contains(out, "hi-out") || !strings.Contains(out, "err-out") {
		t.Fatalf("unexpected proc result code=%d out=%q", code, out)
	}

	// SFTP write/read/list
	projDir := filepath.Join(tmp, "proj")
	os.MkdirAll(projDir, 0o755)
	if err := WriteRemoteFile(ctx, pool, "srv1", filepath.Join(projDir, "a.txt"), "hello remote"); err != nil {
		t.Fatalf("sftp write: %v", err)
	}
	content, err := ReadRemoteFile(ctx, pool, "srv1", filepath.Join(projDir, "a.txt"))
	if err != nil || content != "hello remote" {
		t.Fatalf("sftp read: %q %v", content, err)
	}
	p, entries, err := ListRemoteDirs(ctx, pool, "srv1", tmp)
	if err != nil || p != tmp || len(entries) != 2 {
		t.Fatalf("sftp list: %s %+v %v", p, entries, err)
	}

	// Kill running long command
	longProc, err := StartRemoteProcess(context.Background(), cli, "t2", "sh", []string{"-c", "sleep 30"}, tmp, nil, 1024)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	longProc.Kill()
	code2, _ := longProc.Wait(ctx)
	if time.Since(start) > 5*time.Second {
		t.Fatalf("kill took too long: code=%d", code2)
	}

	// PTY
	pty, err := StartPTY(cli, sub, 80, 24)
	if err != nil {
		t.Fatalf("pty start: %v", err)
	}
	defer pty.Close()
	pty.Write([]byte("echo PTY_MARKER_OK\nexit\n"))
	buf := make([]byte, 4096)
	var collected string
	for len(collected) < 2000 {
		n, rerr := pty.Read(buf)
		if n > 0 {
			collected += string(buf[:n])
		}
		if rerr != nil || strings.Contains(collected, "PTY_MARKER_OK\r\n") {
			break
		}
	}
	if !strings.Contains(collected, "PTY_MARKER_OK") {
		t.Fatalf("pty output missing marker: %q", collected)
	}
}
