// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"fmt"
	"math/big"
	"time"
)

// ephemeralCertLifetime is how long one boot's self-signed certificate stays
// valid. A year keeps long-lived E2E stacks working without re-fetching
// metadata, while still expiring: sealed provider snapshots reference this
// cert, so operators re-fetch /metadata and reseal after a restart anyway
// (the key rotates every boot regardless of this window).
const ephemeralCertLifetime = 8760 * time.Hour

// newEphemeralKeyPair mints a fresh 2048-bit RSA key and a self-signed
// certificate for one process lifetime. The key is deliberately ephemeral —
// unlike mock-oidc-idp's fixed test key — so no key material can be scraped
// from the image, committed, or replayed across restarts: every boot
// invalidates previously sealed metadata_xml snapshots, and the README and
// AGENTS.md document the re-fetch-and-reseal step. Callers must never log,
// persist, or export the returned key.
func newEphemeralKeyPair(now time.Time) (*rsa.PrivateKey, *x509.Certificate, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, nil, fmt.Errorf("mock-saml-idp: generate ephemeral key: %w", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, nil, fmt.Errorf("mock-saml-idp: generate serial: %w", err)
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "eshu-mock-saml-idp"},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.Add(ephemeralCertLifetime),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("mock-saml-idp: self-sign ephemeral certificate: %w", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, nil, fmt.Errorf("mock-saml-idp: parse ephemeral certificate: %w", err)
	}
	return key, cert, nil
}
