// Package web serves the locally bundled catalog. No assets come from a CDN.
package web

import (
	"embed"
	"net/http"
)

//go:embed dist
var assets embed.FS

func ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(405)
		return
	}
	filename := r.URL.Path
	switch filename {
	case "/", "/index.html":
		filename = "/index.html"
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case "/catalog.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "/catalog.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "/landscape.svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	case "/favicon.ico":
		w.WriteHeader(204)
		return
	default:
		http.NotFound(w, r)
		return
	}
	data, err := assets.ReadFile("dist" + filename)
	if err != nil {
		http.Error(w, "Catalog assets unavailable. Build with make build.", 503)
		return
	}
	w.Write(data)
}
