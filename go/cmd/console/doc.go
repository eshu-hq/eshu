// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main runs the eshu-console binary, a minimal static HTTP server for
// the built Eshu Console single-page application (apps/console/dist).
//
// It serves static assets with immutable caching under /assets/, falls back to
// index.html for client-side SPA routes, exposes GET /healthz and GET /readyz
// probes, and refuses API prefixes (/api, /eshu-api) with 404 so misrouted API
// traffic never receives HTML silently.
package main
