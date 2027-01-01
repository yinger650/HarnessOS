package session

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"io"
	"maps"
	"mime"
	"net/http"
	"time"
)

const (
	cookieName  = "hos_session"
	sessionPath = "/api/v1/session"
	codeTTL     = time.Minute
	sessionTTL  = 8 * time.Hour
)

type browserSession struct {
	csrf  string
	until time.Time
}

// URL is only for the UID-authenticated CLI. Fragments never go on HTTP
// request lines. The browser clears the fragment before posting the code.
func (g *Gate) URL() string {
	if g.host == "" {
		return ""
	}
	code := rand.Text()
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	maps.DeleteFunc(g.codes, func(_ string, expires time.Time) bool { return !now.Before(expires) })
	g.codes[code] = now.Add(codeTTL)
	return "http://" + g.host + "/#code=" + code
}

func (g *Gate) consume(code string) (string, browserSession, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	expiry, ok := g.codes[code]
	delete(g.codes, code)
	if !ok || !now.Before(expiry) {
		return "", browserSession{}, false
	}
	maps.DeleteFunc(g.sessions, func(_ string, s browserSession) bool { return !now.Before(s.until) })
	id := rand.Text()
	session := browserSession{csrf: rand.Text(), until: now.Add(sessionTTL)}
	g.sessions[id] = session
	return id, session, true
}

func (g *Gate) lookup(r *http.Request) (browserSession, bool) {
	cookies := r.CookiesNamed(cookieName)
	if len(cookies) != 1 {
		return browserSession{}, false
	}
	key := cookies[0].Value
	g.mu.Lock()
	defer g.mu.Unlock()
	s, ok := g.sessions[key]
	if !ok || !g.now().Before(s.until) {
		delete(g.sessions, key)
		return browserSession{}, false
	}
	return s, true
}

func (g *Gate) sameOrigin(r *http.Request, read bool) bool {
	if g.host == "" || r.Host != g.host {
		return false
	}
	// In particular, another loopback port is same-site but not same-origin.
	if sites := r.Header.Values("Sec-Fetch-Site"); len(sites) > 0 &&
		(len(sites) != 1 || (sites[0] != "same-origin" && sites[0] != "none")) {
		return false
	}
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return read
	}
	return len(origins) == 1 && origins[0] == "http://"+g.host
}

// Web wraps the API, including SSE and logs. Static assets are served outside
// this middleware. Only the one-use exchange can precede session authentication.
func (g *Gate) Web(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		read := r.Method == http.MethodGet || r.Method == http.MethodHead
		if !g.sameOrigin(r, read) {
			reject(w, http.StatusForbidden)
			return
		}
		if r.URL.Path == sessionPath && r.Method == http.MethodPost {
			g.exchange(w, r)
			return
		}
		s, ok := g.lookup(r)
		if !ok {
			reject(w, http.StatusUnauthorized)
			return
		}
		if r.URL.Path == sessionPath {
			if r.Method != http.MethodGet {
				reject(w, http.StatusMethodNotAllowed)
				return
			}
			g.respond(w, s)
			return
		}
		if !read {
			values := r.Header.Values("X-CSRF-Token")
			if len(values) != 1 || subtle.ConstantTimeCompare([]byte(values[0]), []byte(s.csrf)) != 1 {
				reject(w, http.StatusForbidden)
				return
			}
		}
		// A long-running SSE handler observes session expiry via ctx.Done().
		ctx, cancel := context.WithTimeout(r.Context(), s.until.Sub(g.now()))
		defer cancel()
		next.ServeHTTP(w, g.authorized(r.WithContext(ctx)))
	})
}

func (g *Gate) exchange(w http.ResponseWriter, r *http.Request) {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" || r.URL.RawQuery != "" {
		reject(w, http.StatusBadRequest)
		return
	}
	var payload struct {
		Code string `json:"code"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&payload) != nil || payload.Code == "" || decoder.Decode(new(any)) != io.EOF {
		reject(w, http.StatusBadRequest)
		return
	}
	id, s, ok := g.consume(payload.Code)
	if !ok {
		reject(w, http.StatusUnauthorized)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: id, Path: "/api/v1", HttpOnly: true, SameSite: http.SameSiteStrictMode,
		MaxAge: int(sessionTTL / time.Second), Expires: s.until.UTC(),
	})
	g.respond(w, s)
}

func (g *Gate) respond(w http.ResponseWriter, s browserSession) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"csrf": s.csrf, "scope": g.actor()})
}
