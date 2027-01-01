package session

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func identity(w http.ResponseWriter, r *http.Request) {
	io.WriteString(w, Actor(r))
}

func TestSocketPeer(t *testing.T) {
	// Keep sun_path short on Darwin even when the user's TMPDIR is long.
	dir, err := os.MkdirTemp("/tmp", "hos-peer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "api.sock")
	for _, uid := range []int{os.Getuid(), os.Getuid() + 1} {
		g := New("127.0.0.1:10001", uid)
		listener, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		server := http.Server{Handler: g.Local(http.HandlerFunc(identity)), ConnContext: g.ConnContext}
		done := make(chan error, 1)
		go func() { done <- server.Serve(listener) }()
		transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", path)
		}}
		client := http.Client{Transport: transport, Timeout: 5 * time.Second}
		for _, path := range []string{"/api/v1/services/s/logs", "/api/v1/services/s/actions"} {
			method := "GET"
			if path == "/api/v1/services/s/actions" {
				method = "POST"
			}
			req, err := http.NewRequest(method, "http://unix"+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("X-UID", fmt.Sprint(uid))
			req.Header.Set("X-Actor", "privileged")
			resp, err := client.Do(req)
			if err != nil {
				server.Close()
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			if uid == os.Getuid() {
				if resp.StatusCode != 200 || string(data) != fmt.Sprintf("uid:%d", uid) {
					t.Error("peer identity not propagated")
				}
			} else if resp.StatusCode != 403 {
				t.Error("different UID accepted", resp.StatusCode)
			}
		}
		transport.CloseIdleConnections()
		server.Close()
		if err := <-done; err != http.ErrServerClosed {
			t.Fatal(err)
		}
	}
}

func TestNonSocketDenied(t *testing.T) {
	g := New("127.0.0.1:10001", os.Getuid())
	req := httptest.NewRequest("GET", "/api/v1/system", nil)
	if Actor(req) != "" {
		t.Error("unauthenticated actor")
	}
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	for _, ctx := range []context.Context{req.Context(), g.ConnContext(req.Context(), left)} {
		rr := httptest.NewRecorder()
		g.Local(http.HandlerFunc(identity)).ServeHTTP(rr, req.WithContext(ctx))
		if rr.Code != 403 {
			t.Fatal("missing Unix peer accepted", rr.Code)
		}
	}
}

func TestServerPeer(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "hos-server-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(dir)
	path := filepath.Join(dir, "test.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if !VerifyPeer(conn, os.Getuid()) || VerifyPeer(conn, os.Getuid()+1) {
		t.Fatal("peer identity mismatch")
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if VerifyPeer(a, os.Getuid()) {
		t.Fatal("missing peer accepted")
	}
}
