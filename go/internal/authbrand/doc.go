// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package authbrand owns the rules for the operator-chosen branding of a
// login provider on the pre-auth login page (#12774, epic #12773): the
// button label and the icon preset.
//
// Both values are written by an administrator and then served to anonymous
// callers, so they are treated as untrusted text at every hop. The package
// holds the one write-time check (NormalizeDisplayLabel,
// NormalizeBrandPreset) and the one read-time derivation (DisplayLabel,
// IconHint) so the admin write path, the local API, and the shared core auth
// wiring cannot drift apart. The read-time derivation re-validates what a row
// holds and falls back to the generic protocol label and icon when a stored
// value fails today's rules.
//
// The package is dependency-free and stateless. It never sees an issuer,
// domain, organisation name, or credential, and its error values never echo
// the rejected input.
package authbrand
