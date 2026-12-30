// Package server serves the workbench and its API on the loopback interface.
package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"ackfork/api"
	"ackfork/evidence"
	"ackfork/external"
	"ackfork/history"
	"ackfork/review"
)

// New returns the full handler.
func New(g *api.Engine, site fs.FS) http.Handler {
	busy := make(chan struct{}, 2) // runs are CPU bound
	mux := http.NewServeMux()
	files := http.FileServerFS(site)
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			files.ServeHTTP(w, r)
			return
		}
		b, err := fs.ReadFile(site, "index.html")
		if err != nil {
			fail(w, http.StatusInternalServerError, "the web app is not built")
			return
		}
		// Tells the page that a local engine is present, so it need not probe for one.
		b = bytes.Replace(b, []byte(`name="ackfork-engine" content="browser"`), []byte(`name="ackfork-engine" content="local"`), 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(b)
	})
	mux.HandleFunc("POST /api/{path...}", func(w http.ResponseWriter, r *http.Request) {
		if t, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); t != "application/json" {
			fail(w, http.StatusUnsupportedMediaType, "send application/json")
			return
		}
		limit := int64(1 << 20)
		switch r.PathValue("path") {
		case "verify", "assure":
			limit = evidence.MaxSealed + 1<<16
		case "trace":
			limit = review.MaxCase
		case "external":
			limit = external.MaxEvidence
		case "audit":
			limit = history.MaxRows * 512
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
		if err != nil {
			fail(w, http.StatusRequestEntityTooLarge, "request too large")
			return
		}
		select {
		case busy <- struct{}{}:
			defer func() { <-busy }()
		case <-r.Context().Done():
			return
		}
		v, err := g.Handle(r.Context(), r.PathValue("path"), body)
		if err != nil {
			var e *api.Error
			if errors.As(err, &e) {
				fail(w, http.StatusBadRequest, e.Msg)
				return
			}
			if r.Context().Err() != nil {
				return // the page left or pressed Stop
			}
			log.Printf("%s: %v", r.URL.Path, err)
			fail(w, http.StatusInternalServerError, "the engine failed, see the terminal")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	})
	return guard(mux)
}

func fail(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// guard refuses other hosts and origins, so a web page elsewhere cannot drive
// the lab through the visitor's browser.
func guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !Loopback(r.Host) {
			fail(w, http.StatusForbidden, "this server only answers on localhost")
			return
		}
		if o := r.Header.Get("Origin"); o != "" {
			u, err := url.Parse(o)
			if err != nil || u.Host != r.Host {
				fail(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self' 'wasm-unsafe-eval'; worker-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		if !strings.HasPrefix(r.URL.Path, "/assets/") {
			h.Set("Cache-Control", "no-cache")
		}
		next.ServeHTTP(w, r)
	})
}

// Loopback reports whether an address stays on this computer.
func Loopback(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// Serve listens on a loopback address until it fails.
func Serve(addr string, h http.Handler, ready func(url string)) error {
	if !Loopback(addr) {
		return errors.New("address must be loopback, for example 127.0.0.1:7117")
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	ready("http://" + l.Addr().String())
	s := &http.Server{Handler: h, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	return s.Serve(l)
}
