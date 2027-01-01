package session

import (
	"context"
	"net"
	"net/http"
)

type peerKey struct{}

// ConnContext belongs on the Unix http.Server. Obtain credentials from the
// accepted descriptor while it is valid, before parsing any HTTP requests.
func (g *Gate) ConnContext(ctx context.Context, c net.Conn) context.Context {
	uid := connectionUID(c)
	if uid < 0 {
		return ctx
	}
	return context.WithValue(ctx, peerKey{}, uid)
}

// Local denies missing peer metadata, including a misconfigured http.Server.
func (g *Gate) Local(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uid, ok := r.Context().Value(peerKey{}).(int)
		if !ok || uid < 0 || uid != g.uid {
			reject(w, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, g.authorized(r))
	})
}

// VerifyPeer checks the connected daemon before the client sends any request data.
func VerifyPeer(c net.Conn, expected int) bool { return expected >= 0 && connectionUID(c) == expected }
func connectionUID(c net.Conn) int {
	conn, ok := c.(*net.UnixConn)
	if !ok {
		return -1
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return -1
	}
	var uid int
	var lookupErr error
	err = raw.Control(func(fd uintptr) { uid, lookupErr = peerUID(int(fd)) })
	if err != nil || lookupErr != nil {
		return -1
	}
	return uid
}
