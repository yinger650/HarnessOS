package session

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yinger650/HarnessOS/contracts"
)

const (
	host         = "127.0.0.1:30480"
	origin       = "http://" + host
	exchangePath = "/api/v1/session"
	actionPath   = "/api/v1/services/s/actions"
	logsPath     = "/api/v1/services/s/logs"
)

type response struct{ CSRF, Scope string }

func extract(t *testing.T, g *Gate) string {
	t.Helper()
	u, err := url.Parse(g.URL())
	if err != nil || u.Scheme != "http" || u.Host != host || u.Path != "/" || u.RawQuery != "" || !strings.HasPrefix(u.Fragment, "code=") {
		t.Fatal("unsafe login URL")
	}
	code := strings.TrimPrefix(u.Fragment, "code=")
	if len(code) < 22 {
		t.Fatal("missing short code")
	}
	return code
}

func request(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, origin+path, strings.NewReader(body))
	if method != "GET" {
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
	}
	return req
}

func serve(g *Gate, req *http.Request) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	g.Web(http.HandlerFunc(identity)).ServeHTTP(rr, req)
	return rr
}

func exchange(code string) *http.Request {
	return request("POST", exchangePath, fmt.Sprintf("{\"code\":%q}", code))
}

func login(t *testing.T, g *Gate) (*http.Cookie, response) {
	t.Helper()
	code := extract(t, g)
	rr := serve(g, exchange(code))
	cookies := rr.Result().Cookies()
	var body response
	if rr.Code != 200 || len(cookies) != 1 || json.Unmarshal(rr.Body.Bytes(), &body) != nil || len(body.CSRF) < 22 || body.Scope == "" {
		t.Fatal("login failed", rr.Code)
	}
	cookie := cookies[0]
	if cookie.Name != "hos_session" || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Domain != "" || cookie.Path != "/api/v1" || cookie.MaxAge <= 0 {
		t.Fatal("unsafe session cookie")
	}
	if cookie.Value == body.CSRF || strings.Contains(rr.Body.String(), cookie.Value) || strings.Contains(rr.Body.String(), code) || rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("credentials disclosed")
	}
	return cookie, body
}

func assertDenied(t *testing.T, rr *httptest.ResponseRecorder, status int) {
	t.Helper()
	var failure contracts.Failure
	if rr.Code != status || json.Unmarshal(rr.Body.Bytes(), &failure) != nil ||
		failure.Error.RequestID == "" || failure.Error.Code == "" || failure.Error.Message == "" || failure.Error.Retryable ||
		rr.Header().Get("Access-Control-Allow-Origin") != "" || rr.Header().Get("Set-Cookie") != "" {
		t.Fatalf("expected an authentication error, want %d got %d", status, rr.Code)
	}
}

func TestBrowserFlow(t *testing.T) {
	// Real ephemeral loopback listener and cookie jar. Browsers strip the
	// fragment locally before exchanging the code in a JSON request body.
	server := httptest.NewUnstartedServer(nil)
	defer server.Close()
	g := New(server.Listener.Addr().String(), os.Getuid())
	server.Config.Handler = g.Web(http.HandlerFunc(identity))
	server.Start()
	u, err := url.Parse(g.URL())
	if err != nil || u.Host != server.Listener.Addr().String() || u.RawQuery != "" {
		t.Fatal("invalid URL")
	}
	data, err := url.ParseQuery(u.Fragment)
	if err != nil || data.Get("code") == "" {
		t.Fatal("missing fragment")
	}
	client := server.Client()
	client.Jar, err = cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client.Timeout = 5 * time.Second
	send := func(method, path, body, csrf string) string {
		req, err := http.NewRequest(method, server.URL+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if method != "GET" {
			req.Header.Set("Origin", server.URL)
			req.Header.Set("Content-Type", "application/json; charset=utf-8")
			if csrf != "" {
				req.Header.Set("X-CSRF-Token", csrf)
			}
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal("request denied", resp.StatusCode)
		}
		return string(raw)
	}
	raw := send("POST", exchangePath, fmt.Sprintf("{\"code\":%q}", data.Get("code")), "")
	var result response
	if err := json.Unmarshal([]byte(raw), &result); err != nil || result.CSRF == "" || result.Scope == "" {
		t.Fatal("credentials unavailable")
	}
	if send("GET", exchangePath, "", "") != raw {
		t.Error("session scope or csrf changed on reload")
	}
	want := fmt.Sprintf("uid:%d", os.Getuid())
	if send("GET", logsPath, "", "") != want || send("GET", "/api/v1/events", "", "") != want || send("POST", actionPath, "{}", result.CSRF) != want {
		t.Error("actor mismatch")
	}
}

func TestOneUseAndExpiry(t *testing.T) {
	g := New(host, 1)
	now := time.Now()
	g.now = func() time.Time { return now }
	expired := extract(t, g)
	now = now.Add(time.Minute)
	assertDenied(t, serve(g, exchange(expired)), 401)
	now = now.Add(-time.Minute)
	assertDenied(t, serve(g, exchange(expired)), 401)

	code := extract(t, g)
	now = now.Add(59 * time.Second)
	var wg sync.WaitGroup
	var successes atomic.Int32
	for range 24 {
		wg.Go(func() {
			rr := serve(g, exchange(code))
			if rr.Code == 200 {
				successes.Add(1)
			} else if rr.Code != 401 {
				t.Error("unexpected status", rr.Code)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatal("one-use code consumed", successes.Load(), "times")
	}
	cookie, _ := login(t, g)
	req := request("GET", logsPath, "")
	req.AddCookie(cookie)
	assertDenied(t, serve(New(host, 1), req), 401)
	now = now.Add(time.Duration(cookie.MaxAge) * time.Second)
	assertDenied(t, serve(g, req), 401)
}

func TestMalformedExchange(t *testing.T) {
	g := New(host, 1)
	code := extract(t, g)
	for _, test := range []struct {
		body  string
		media string
	}{
		{"", "application/json"},
		{"{}", "application/json"},
		{"{\"code\":2}", "application/json"},
		{"{\"code\":\"a\",\"extra\":1}", "application/json"},
		{"{\"code\":\"a\"}{}", "application/json"},
		{"{\"code\":\"" + strings.Repeat("a", 4096) + "\"}", "application/json"},
		{"{\"code\":\"" + code + "\"}", "text/plain"},
	} {
		req := request("POST", exchangePath, test.body)
		req.Header.Set("Content-Type", test.media)
		rr := serve(g, req)
		assertDenied(t, rr, 400)
		if strings.Contains(rr.Body.String(), code) {
			t.Error("failure echoed credential")
		}
	}
	req := exchange(code)
	req.URL.RawQuery = "code=" + code
	assertDenied(t, serve(g, req), 400)
	req = exchange(code)
	req.Header.Del("Origin")
	assertDenied(t, serve(g, req), 403)
	req = exchange(code)
	req.Host = "bad.invalid"
	assertDenied(t, serve(g, req), 403)
	if serve(g, exchange(code)).Code != 200 {
		t.Fatal("invalid exchange consumed code")
	}
}

func TestBrowserBoundaries(t *testing.T) {
	g := New(host, 1)
	cookie, body := login(t, g)
	_, other := login(t, g)
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		req := request(method, actionPath, "")
		req.AddCookie(cookie)
		assertDenied(t, serve(g, req), 403)
		req.Header.Set("X-CSRF-Token", other.CSRF)
		assertDenied(t, serve(g, req), 403)
		req.Header.Set("X-CSRF-Token", body.CSRF)
		if rr := serve(g, req); rr.Code != 200 || rr.Body.String() != "uid:1" {
			t.Fatal("valid write denied", method, rr.Code)
		}
		req.Header.Add("X-CSRF-Token", "duplicate")
		assertDenied(t, serve(g, req), 403)
		req.Header.Set("X-CSRF-Token", body.CSRF)
		req.Header.Del("Origin")
		assertDenied(t, serve(g, req), 403)
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Host = "attacker.invalid" },
		func(r *http.Request) { r.Host = "localhost:30480" },
		func(r *http.Request) { r.Host = "127.0.0.1:30481" },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:30481") },
		func(r *http.Request) { r.Header.Set("Origin", "https://"+host) },
		func(r *http.Request) { r.Header.Add("Origin", "http://attacker.invalid") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
	} {
		for _, method := range []string{"GET", "POST"} {
			req := request(method, logsPath, "")
			req.AddCookie(cookie)
			req.Header.Set("Origin", origin)
			req.Header.Set("X-CSRF-Token", body.CSRF)
			modify(req)
			assertDenied(t, serve(g, req), 403)
		}
	}
}

func TestUnauthorizedStreamsAndLogs(t *testing.T) {
	g := New(host, 1)
	cookie, _ := login(t, g)
	for _, path := range []string{logsPath, "/api/v1/events", exchangePath, "/api/v1/system", actionPath} {
		method := "GET"
		if path == actionPath {
			method = "POST"
		}
		req := request(method, path, "")
		req.Header.Set("X-UID", "1")
		assertDenied(t, serve(g, req), 401)
		req.AddCookie(&http.Cookie{Name: "hos_session", Value: "invalid"})
		assertDenied(t, serve(g, req), 401)
		req.AddCookie(cookie)
		assertDenied(t, serve(g, req), 401)
	}
}

func TestGateRejectsNonLoopback(t *testing.T) {
	for _, bad := range []string{"", "0.0.0.0:4000", "127.0.0.1", "127.0.0.1:0", "localhost:4000", "127.0.0.1:1234/path", "bad.invalid:80"} {
		g := New(bad, 1)
		if g.URL() != "" {
			t.Error("invalid host issued a code")
		}
		req := request("GET", logsPath, "")
		req.Host = bad
		assertDenied(t, serve(g, req), 403)
	}
}

// Authenticated SSE must not outlive the session. Don't forward browser
// credentials into downstream application handlers, including log readers.
func TestStreamDeadline(t *testing.T) {
	g := New(host, 1)
	now := time.Now()
	g.now = func() time.Time { return now }
	cookie, session := login(t, g)
	now = now.Add(time.Duration(cookie.MaxAge)*time.Second - 5*time.Second)
	req := request("GET", "/api/v1/events", "")
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", session.CSRF)
	req.Header.Set("Origin", origin)
	hit := false
	g.Web(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		until, ok := r.Context().Deadline()
		if !ok || time.Until(until) > 5*time.Second || r.Context().Err() != nil {
			t.Error("stream deadline did not follow session expiry")
		}
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-CSRF-Token") != "" || Actor(r) != "uid:1" {
			t.Error("credentials reached downstream handler")
		}
	})).ServeHTTP(httptest.NewRecorder(), req)
	if !hit {
		t.Error("same-origin event stream rejected")
	}
}
