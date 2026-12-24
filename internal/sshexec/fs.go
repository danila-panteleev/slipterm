package sshexec

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/pkg/sftp"
)

type DirEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

func withSFTP(ctx context.Context, pool *Pool, serverID string, fn func(*sftp.Client) error) error {
	cli, err := pool.Get(ctx, serverID)
	if err != nil {
		return err
	}
	c, err := sftp.NewClient(cli)
	if err != nil {
		pool.Invalidate(serverID)
		return fmt.Errorf("open sftp: %w", err)
	}
	defer c.Close()
	return fn(c)
}

func ResolveRemotePath(ctx context.Context, pool *Pool, serverID, p string) (string, error) {
	resolved := p
	err := withSFTP(ctx, pool, serverID, func(c *sftp.Client) error {
		r, err := c.RealPath(p)
		if err != nil {
			return err
		}
		resolved = r
		return nil
	})
	if err != nil {
		return "", err
	}
	return resolved, nil
}

func HomeDir(ctx context.Context, pool *Pool, serverID string) (string, error) {
	return ResolveRemotePath(ctx, pool, serverID, ".")
}

func ReadRemoteFile(ctx context.Context, pool *Pool, serverID, p string) (string, error) {
	var content string
	err := withSFTP(ctx, pool, serverID, func(c *sftp.Client) error {
		f, err := c.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 16<<20))
		if err != nil {
			return err
		}
		content = string(data)
		return nil
	})
	return content, err
}

func WriteRemoteFile(ctx context.Context, pool *Pool, serverID, p, content string) error {
	return withSFTP(ctx, pool, serverID, func(c *sftp.Client) error {
		if dir := path.Dir(p); dir != "" && dir != "." {
			if err := c.MkdirAll(dir); err != nil {
				return fmt.Errorf("mkdir %s: %w", dir, err)
			}
		}
		f, err := c.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
		if err != nil {
			return err
		}
		_, werr := io.WriteString(f, content)
		cerr := f.Close()
		if werr != nil {
			return werr
		}
		return cerr
	})
}

func ListRemoteDirs(ctx context.Context, pool *Pool, serverID, p string) (string, []DirEntry, error) {
	entries := []DirEntry{}
	var realPath string
	err := withSFTP(ctx, pool, serverID, func(c *sftp.Client) error {
		if p == "" {
			wd, err := c.Getwd()
			if err != nil {
				return err
			}
			p = wd
		}
		rp, err := c.RealPath(p)
		if err != nil {
			return err
		}
		realPath = rp
		infos, err := c.ReadDir(rp)
		if err != nil {
			return err
		}
		for _, info := range infos {
			name := info.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := path.Join(rp, name)
			fi, err := c.Stat(full)
			if err != nil || !fi.IsDir() {
				continue
			}
			entries = append(entries, DirEntry{Name: name, Path: full, IsDir: true, Size: fi.Size()})
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return realPath, entries, nil
}

func MkdirRemote(ctx context.Context, pool *Pool, serverID, dir string) (string, error) {
	rp := dir
	err := withSFTP(ctx, pool, serverID, func(c *sftp.Client) error {
		if err := c.MkdirAll(dir); err != nil {
			return err
		}
		r, err := c.RealPath(dir)
		if err == nil {
			rp = r
		}
		return nil
	})
	return rp, err
}
