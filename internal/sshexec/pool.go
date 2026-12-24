package sshexec

import (
	"context"
	"fmt"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

type Pool struct {
	mu         sync.Mutex
	clients    map[string]*ssh.Client
	credsLoad  func(serverID string) (Credentials, error)
	onHostKey  func(serverID, fp string)
	closed     bool
}

func NewPool(credsLoad func(serverID string) (Credentials, error), onHostKey func(serverID, fp string)) *Pool {
	return &Pool{
		clients:   make(map[string]*ssh.Client),
		credsLoad: credsLoad,
		onHostKey: onHostKey,
	}
}

func (p *Pool) Get(ctx context.Context, serverID string) (*ssh.Client, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, fmt.Errorf("ssh pool closed")
	}
	if c := p.clients[serverID]; c != nil {
		p.mu.Unlock()
		_, _, err := c.SendRequest("keepalive@openssh.com", false, nil)
		if err == nil {
			return c, nil
		}
		p.mu.Lock()
		if p.clients[serverID] == c {
			c.Close()
			delete(p.clients, serverID)
		}
		p.mu.Unlock()
	}
	p.mu.Unlock()

	creds, err := p.credsLoad(serverID)
	if err != nil {
		return nil, err
	}
	cli, _, err := Dial(ctx, creds, func(fp string) {
		if p.onHostKey != nil {
			p.onHostKey(serverID, fp)
		}
	})
	if err != nil {
		return nil, err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		cli.Close()
		return nil, fmt.Errorf("ssh pool closed")
	}
	if existing := p.clients[serverID]; existing != nil {
		p.mu.Unlock()
		cli.Close()
		return existing, nil
	}
	p.clients[serverID] = cli
	p.mu.Unlock()

	go p.keepalive(serverID, cli)
	return cli, nil
}

func (p *Pool) keepalive(serverID string, cli *ssh.Client) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for range t.C {
		_, _, err := cli.SendRequest("keepalive@openssh.com", true, nil)
		if err != nil {
			p.mu.Lock()
			if p.clients[serverID] == cli {
				delete(p.clients, serverID)
			}
			p.mu.Unlock()
			cli.Close()
			return
		}
	}
}

func (p *Pool) Invalidate(serverID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.clients[serverID]; c != nil {
		c.Close()
		delete(p.clients, serverID)
	}
}

func (p *Pool) Ping(ctx context.Context, serverID string) error {
	c, err := p.Get(ctx, serverID)
	if err != nil {
		return err
	}
	_, _, err = c.SendRequest("keepalive@openssh.com", true, nil)
	if err != nil {
		p.Invalidate(serverID)
	}
	return err
}

func (p *Pool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed = true
	for id, c := range p.clients {
		c.Close()
		delete(p.clients, id)
	}
}
