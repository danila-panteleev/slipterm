package sshexec

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type Credentials struct {
	Host               string
	Port               int
	Username           string
	AuthType           string
	PrivateKey         string
	Passphrase         string
	Password           string
	HostKeyFingerprint string
}

func (c Credentials) PortOrDefault() int {
	if c.Port <= 0 {
		return 22
	}
	return c.Port
}

func Dial(ctx context.Context, creds Credentials, onHostKey func(fp string)) (*ssh.Client, string, error) {
	var authMethods []ssh.AuthMethod
	kbInteractive := ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for i := range questions {
			answers[i] = creds.Password
		}
		return answers, nil
	})

	switch creds.AuthType {
	case "key":
		var signer ssh.Signer
		var err error
		if creds.Passphrase != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(creds.PrivateKey), []byte(creds.Passphrase))
		} else {
			signer, err = ssh.ParsePrivateKey([]byte(creds.PrivateKey))
		}
		if err != nil {
			return nil, "", fmt.Errorf("parse private key: %w", err)
		}
		authMethods = append(authMethods, ssh.PublicKeys(signer))
		if creds.Password != "" {
			authMethods = append(authMethods, kbInteractive)
		}
	default:
		authMethods = append(authMethods, ssh.Password(creds.Password), kbInteractive)
	}

	var expectedFP string
	cfg := &ssh.ClientConfig{
		User:            creds.Username,
		Auth:            authMethods,
		HostKeyCallback: nil,
		Timeout:         15 * time.Second,
	}
	cfg.HostKeyCallback = func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		fp := ssh.FingerprintSHA256(key)
		expectedFP = fp
		if creds.HostKeyFingerprint != "" && creds.HostKeyFingerprint != fp {
			return fmt.Errorf("host key fingerprint mismatch: expected %s, got %s", creds.HostKeyFingerprint, fp)
		}
		if onHostKey != nil {
			onHostKey(fp)
		}
		return nil
	}

	addr := fmt.Sprintf("%s:%d", creds.Host, creds.PortOrDefault())
	d := &net.Dialer{Timeout: 15 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, "", fmt.Errorf("connect %s: %w", addr, err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(20 * time.Second))
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		conn.Close()
		msg := err.Error()
		if strings.Contains(msg, "handshake failed") {
			msg = "SSH handshake/auth failed: " + msg
		}
		return nil, "", fmt.Errorf("ssh handshake: %s", msg)
	}
	_ = conn.SetDeadline(time.Time{})
	return ssh.NewClient(sshConn, chans, reqs), expectedFP, nil
}
