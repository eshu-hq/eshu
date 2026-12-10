// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"
)

const (
	indexFileName          = "index.html"
	cacheControlNoStore    = "no-store"
	cacheControlNoCache    = "no-cache"
	cacheControlImmutable  = "public, max-age=31536000, immutable"
	cacheControlStaticFile = "public, max-age=3600"
)

var healthBody = []byte("{\"status\":\"ok\"}\n")

// Server serves the built Eshu Console SPA and health probes from a read-only
// filesystem.
type Server struct {
	distFS     fs.FS
	indexBytes []byte
	indexMod   time.Time
	logger     *slog.Logger
}

// NewHandler validates that distFS contains a readable regular index.html and
// returns an HTTP handler serving static assets, SPA fallback, and probes.
func NewHandler(distFS fs.FS, logger *slog.Logger) (http.Handler, error) {
	if distFS == nil {
		return nil, errors.New("dist filesystem is required")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	f, err := distFS.Open(indexFileName)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", indexFileName, err)
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat %s: %w", indexFileName, err)
	}
	if stat.IsDir() {
		return nil, fmt.Errorf("%s is a directory", indexFileName)
	}
	indexBytes, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", indexFileName, err)
	}
	if len(indexBytes) == 0 {
		return nil, fmt.Errorf("%s is empty", indexFileName)
	}

	return &Server{
		distFS:     distFS,
		indexBytes: indexBytes,
		indexMod:   stat.ModTime(),
		logger:     logger,
	}, nil
}

// ServeHTTP handles probe routes, static file delivery, and SPA fallback.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	setSecurityHeaders(w.Header())

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		w.Header().Set("Cache-Control", cacheControlNoStore)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cleanURLPath := path.Clean("/" + r.URL.Path)

	switch cleanURLPath {
	case "/healthz", "/readyz":
		s.serveHealth(w, r)
		return
	}

	if isReservedAPIPrefix(cleanURLPath) {
		s.serveNotFound(w)
		return
	}

	relPath := strings.TrimPrefix(cleanURLPath, "/")
	if relPath == "" || relPath == indexFileName {
		s.serveIndex(w, r)
		return
	}

	if fs.ValidPath(relPath) && s.tryServeFile(w, r, relPath) {
		return
	}

	// Missing hashed assets under /assets/ must never receive index.html.
	if relPath == "assets" || strings.HasPrefix(relPath, "assets/") {
		s.serveNotFound(w)
		return
	}

	s.serveIndex(w, r)
}

func (s *Server) serveHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", cacheControlNoStore)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	if _, err := w.Write(healthBody); err != nil {
		s.logger.Warn("failed to write health response", "path", r.URL.Path, "error", err)
	}
}

func (s *Server) serveNotFound(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", cacheControlNoStore)
	http.Error(w, "not found", http.StatusNotFound)
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", cacheControlNoCache)
	http.ServeContent(w, r, indexFileName, s.indexMod, bytes.NewReader(s.indexBytes))
}

func (s *Server) tryServeFile(w http.ResponseWriter, r *http.Request, relPath string) bool {
	f, err := s.distFS.Open(relPath)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()

	stat, err := f.Stat()
	if err != nil || stat.IsDir() {
		return false
	}

	if strings.HasPrefix(relPath, "assets/") {
		w.Header().Set("Cache-Control", cacheControlImmutable)
	} else {
		w.Header().Set("Cache-Control", cacheControlStaticFile)
	}

	if rs, ok := f.(io.ReadSeeker); ok {
		http.ServeContent(w, r, stat.Name(), stat.ModTime(), rs)
		return true
	}

	data, err := io.ReadAll(f)
	if err != nil {
		s.logger.Warn("failed to read static asset", "path", relPath, "error", err)
		w.Header().Set("Cache-Control", cacheControlNoStore)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return true
	}
	http.ServeContent(w, r, stat.Name(), stat.ModTime(), bytes.NewReader(data))
	return true
}

func isReservedAPIPrefix(cleanPath string) bool {
	return cleanPath == "/api" ||
		strings.HasPrefix(cleanPath, "/api/") ||
		cleanPath == "/eshu-api" ||
		strings.HasPrefix(cleanPath, "/eshu-api/")
}

func setSecurityHeaders(h http.Header) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
}
