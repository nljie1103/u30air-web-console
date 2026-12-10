package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"strings"
)

//go:embed web/index.html
var desktopPage string

//go:embed web/login.html
var loginPage string

//go:embed web/app.css
var stylesheet string

//go:embed web/app.js
var javascript string

//go:embed web/app-icon.svg
var appIcon string

// Static assets only change with a new binary, so they carry a content ETag
// and browsers revalidate with a cheap 304 instead of downloading them again on
// every page load. The HTML pages stay uncacheable because they depend on the
// login state.
func staticAssets(mux *http.ServeMux) {
	for _, asset := range []struct{ path, contentType, content string }{
		{"/assets/app.css", "text/css; charset=utf-8", stylesheet},
		{"/assets/app.js", "text/javascript; charset=utf-8", javascript},
		{"/assets/app-icon.svg", "image/svg+xml", appIcon},
	} {
		body := []byte(asset.content)
		sum := sha256.Sum256(body)
		etag := `"` + hex.EncodeToString(sum[:8]) + `"`
		contentType := asset.contentType
		mux.HandleFunc("GET "+asset.path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("ETag", etag)
			if match := r.Header.Get("If-None-Match"); match != "" && strings.Contains(match, etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Content-Type", contentType)
			_, _ = w.Write(body)
		})
	}
}
