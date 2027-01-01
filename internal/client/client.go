// Package client speaks HTTP only over the current user's Unix socket.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yinger650/HarnessOS/contracts"
	"github.com/yinger650/HarnessOS/internal/session"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

func Home() (string, error) {
	path := os.Getenv("HOS_HOME")
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if runtime.GOOS == "darwin" {
			path = filepath.Join(home, "Library", "Application Support", "HarnessOS")
		} else {
			path = filepath.Join(home, ".local", "share", "harnessos")
		}
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", errors.New("HOS_HOME must be an absolute clean directory")
	}
	return path, nil
}

type Client struct{ http *http.Client }

func New(home string) *Client {
	socket := filepath.Join(home, "hos.sock")
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		conn, err := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", socket)
		if err != nil {
			return nil, err
		}
		if !session.VerifyPeer(conn, os.Getuid()) {
			conn.Close()
			return nil, errors.New("daemon uid mismatch")
		}
		return conn, nil
	}}
	return &Client{&http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}
}

type Error struct {
	Status int
	Code   string
}

func (e *Error) Error() string { return fmt.Sprintf("%s (HTTP %d)", e.Code, e.Status) }
func (c *Client) Call(ctx context.Context, method, path string, data []byte, key string, rev int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost/api/v1"+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", key)
		if rev == 0 {
			req.Header.Set("If-None-Match", "*")
		} else {
			req.Header.Set("If-Match", fmt.Sprintf(`"%d"`, rev))
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("hosd unavailable, start hosd --foreground with the same HOS_HOME")
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		var problem contracts.Failure
		if json.Unmarshal(body, &problem) != nil || problem.Error.Code == "" {
			problem.Error.Code = "INVALID_RESPONSE"
		}
		return nil, &Error{res.StatusCode, problem.Error.Code}
	}
	return body, nil
}
func (c *Client) Events(ctx context.Context, w io.Writer, after string) error {
	req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost/api/v1/events", nil)
	if err != nil {
		return err
	}
	if after != "" {
		req.Header.Set("Last-Event-ID", after)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return &Error{res.StatusCode, "EVENT_STREAM_FAILED"}
	}
	_, err = io.Copy(w, res.Body)
	return err
}
