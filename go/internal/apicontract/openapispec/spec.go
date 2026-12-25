// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package openapispec

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"io"
	"sync"
)

//go:embed openapi.generated.json.gz
var compressedSpec []byte

var (
	specOnce sync.Once
	specBody string
)

// Spec returns the embedded OpenAPI 3.0 JSON snapshot.
func Spec() string {
	specOnce.Do(func() {
		gz, err := gzip.NewReader(bytes.NewReader(compressedSpec))
		if err != nil {
			panic("openapispec: invalid embedded gzip snapshot: " + err.Error())
		}
		defer func() { _ = gz.Close() }()
		raw, err := io.ReadAll(gz)
		if err != nil {
			panic("openapispec: read embedded snapshot: " + err.Error())
		}
		specBody = string(raw)
	})
	return specBody
}
