// Package session authenticates the two local transports of hosd. Unix-socket
// and browser requests for the same OS user share one idempotency namespace.
package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

type Gate struct {
	host string
	uid  int
	now  func() time.Time

	mu       sync.Mutex
	codes    map[string]time.Time
	sessions map[string]browserSession
}

// New takes the actual address of the bound IPv4 loopback listener. An invalid
// host disables the browser transport, while Local still requires a valid UID.
func New(host string, uid int) *Gate {
	g := &Gate{uid: uid, now: time.Now, codes: make(map[string]time.Time), sessions: make(map[string]browserSession)}
	ip, port, err := net.SplitHostPort(host)
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err == nil && ip == "127.0.0.1" && parseErr == nil && n != 0 && host == "127.0.0.1:"+strconv.FormatUint(n, 10) && uid >= 0 {
		g.host = host
	}
	return g
}

type actorKey struct{}

func (g *Gate) actor() string { return "uid:" + strconv.Itoa(g.uid) }

// Actor returns the authenticated principal or "" outside the gate. Neither
// client-supplied identity headers nor a token value are used as an actor.
func Actor(r *http.Request) string {
	actor, _ := r.Context().Value(actorKey{}).(string)
	return actor
}

func (g *Gate) authorized(r *http.Request) *http.Request {
	ctx := context.WithValue(r.Context(), actorKey{}, g.actor())
	next := r.Clone(ctx)
	next.Header.Del("Cookie")
	next.Header.Del("X-CSRF-Token")
	return next
}

func reject(w http.ResponseWriter, status int) {
	code, message := "FORBIDDEN", "无权访问本地服务"
	switch status {
	case http.StatusUnauthorized:
		code, message = "UNAUTHENTICATED", "请通过 hos ui 重新登录"
	case http.StatusBadRequest:
		code, message = "INVALID_REQUEST", "会话请求格式无效"
	case http.StatusMethodNotAllowed:
		code, message = "METHOD_NOT_ALLOWED", "不支持此会话操作"
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(contracts.Failure{Error: contracts.Problem{
		Code: code, Message: message, RequestID: rand.Text(),
	}})
}
