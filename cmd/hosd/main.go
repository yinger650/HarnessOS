// hosd serves a private user socket and an ephemeral IPv4 loopback listener.
// No privilege elevation, login items or existing launchd services are modified.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/yinger650/HarnessOS/internal/api"
	"github.com/yinger650/HarnessOS/internal/client"
	"github.com/yinger650/HarnessOS/internal/host"
	"github.com/yinger650/HarnessOS/internal/session"
	"github.com/yinger650/HarnessOS/internal/store"
	"github.com/yinger650/HarnessOS/web"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("hosd 0.1.0-dev")
		return
	}
	if len(os.Args) != 2 || os.Args[1] != "--foreground" {
		fmt.Fprintln(os.Stderr, "usage: hosd --foreground | --version")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "hosd:", err)
		os.Exit(1)
	}
}
func listen(home string) (net.Listener, error) {
	path := filepath.Join(home, "hos.sock")
	if f, err := os.Lstat(path); err == nil {
		if f.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("refusing to replace non-socket")
		}
		if err = os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err = os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
func run(parent context.Context) error {
	home, err := client.Home()
	if err != nil {
		return err
	}
	db, err := store.Open(home)
	if err != nil {
		return err
	}
	defer db.Close()
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer tcp.Close()
	sock, err := listen(home)
	if err != nil {
		return err
	}
	defer sock.Close()
	h, err := host.New(db)
	if err != nil {
		return err
	}
	defer h.Manager.Shutdown()
	addr := tcp.Addr().String()
	gate := session.New(addr, os.Getuid())
	common := api.Handler(h)
	local := http.NewServeMux()
	local.HandleFunc("GET /api/v1/ui", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		json.NewEncoder(w).Encode(map[string]string{"url": gate.URL()})
	})
	local.Handle("/", common)
	browser := http.NewServeMux()
	browser.Handle("/api/", gate.Web(common))
	browser.HandleFunc("/", web.ServeHTTP)
	secure := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != addr {
			http.Error(w, "Forbidden", 403)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; object-src 'none'; form-action 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		browser.ServeHTTP(w, r)
	})
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	server := func(handler http.Handler) *http.Server {
		return &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, Handler: handler, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	}
	a, b := server(gate.Local(local)), server(secure)
	a.ConnContext = gate.ConnContext
	done := make(chan error, 2)
	go func() { done <- a.Serve(sock) }()
	go func() { done <- b.Serve(tcp) }()
	fmt.Println("HarnessOS ready. Run hos ui in another terminal.")
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		select {
		case now := <-tick.C:
			h.Tick(now)
			continue
		case <-ctx.Done():
		case err = <-done:
		}
		cancel()
		timeout, stop := context.WithTimeout(context.Background(), 4*time.Second)
		defer stop()
		if a.Shutdown(timeout) != nil {
			a.Close()
		}
		if b.Shutdown(timeout) != nil {
			b.Close()
		}
		return err
	}
}
