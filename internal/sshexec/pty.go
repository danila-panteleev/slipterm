package sshexec

import (
	"io"
	"sync"

	"golang.org/x/crypto/ssh"
)

type PTYSess struct {
	sess  *ssh.Session
	stdin io.WriteCloser
	out   io.Reader
	done  chan struct{}
	once  sync.Once
}

func StartPTY(client *ssh.Client, cwd string, cols, rows uint32) (*PTYSess, error) {
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", int(rows), int(cols), modes); err != nil {
		sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	p := &PTYSess{sess: sess, stdin: stdin, out: stdout, done: make(chan struct{})}

	if err := sess.Shell(); err != nil {
		sess.Close()
		return nil, err
	}

	go func() {
		_ = sess.Wait()
		p.once.Do(func() { close(p.done) })
	}()

	if cwd != "" {
		_, _ = p.stdin.Write([]byte("cd " + shellQuote(cwd) + "\n"))
	}
	return p, nil
}

func (p *PTYSess) Read(b []byte) (int, error) {
	return p.out.Read(b)
}

func (p *PTYSess) Write(b []byte) (int, error) {
	return p.stdin.Write(b)
}

func (p *PTYSess) Resize(cols, rows uint32) error {
	if cols == 0 || rows == 0 {
		return nil
	}
	return p.sess.WindowChange(int(rows), int(cols))
}

func (p *PTYSess) Done() <-chan struct{} {
	return p.done
}

func (p *PTYSess) Close() {
	_ = p.sess.Close()
	p.once.Do(func() { close(p.done) })
}
