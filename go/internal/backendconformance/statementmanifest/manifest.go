// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package statementmanifest

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"gopkg.in/yaml.v3"
)

// MinExemptionAnchorLength floors exemption anchors to prevent glue-only
// fragments from matching sibling reads.
const MinExemptionAnchorLength = 16

// StatementBuilderCoverage groups all discovered statement builders in one file.
type StatementBuilderCoverage struct {
	File     string             `yaml:"file"`
	Builders []StatementBuilder `yaml:"builders"`
}

// StatementVariant is the statically known text of one built statement.
type StatementVariant struct {
	Template  string   `yaml:"template,omitempty"`
	Fragments []string `yaml:"fragments,omitempty"`
}

// StatementBuilder records one enclosing production symbol that builds
// sourcecypher.Statements.
type StatementBuilder struct {
	Symbol       string             `yaml:"symbol"`
	Count        int                `yaml:"count"`
	Operation    string             `yaml:"operation,omitempty"`
	Variants     []StatementVariant `yaml:"variants"`
	SourceDigest string             `yaml:"source_sha256,omitempty"`
	Exempt       string             `yaml:"exempt,omitempty"`
}

// ReadExemption excuses one always-empty recorded read by the builder
// identity that produced it and a stable anchor its text must contain.
type ReadExemption struct {
	Callsite string `yaml:"callsite"`
	Anchor   string `yaml:"anchor"`
	Reason   string `yaml:"reason"`
}

// BuilderManifest is the checked-in inventory of production Cypher statement
// builders and read exemptions.
type BuilderManifest struct {
	Version        int                        `yaml:"version"`
	Builders       []StatementBuilderCoverage `yaml:"builders"`
	ReadExemptions []ReadExemption            `yaml:"read_exemptions,omitempty"`
}

// GoDir returns the go module subdirectory containing this source tree.
func GoDir() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", errors.New("resolve statementmanifest package file")
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(file)))), nil
}

// LoadBuilderManifest reads and parses a builder manifest file.
func LoadBuilderManifest(path string) (BuilderManifest, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- path is a testdata manifest chosen by the caller
	if err != nil {
		return BuilderManifest{}, fmt.Errorf("read builder manifest: %w", err)
	}
	var manifest BuilderManifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		return BuilderManifest{}, fmt.Errorf("parse builder manifest: %w", err)
	}
	for i := range manifest.ReadExemptions {
		manifest.ReadExemptions[i].Callsite = CanonicalCallsite(manifest.ReadExemptions[i].Callsite)
	}
	return manifest, nil
}

// CanonicalCallsiteSymbol normalizes a builder-identity symbol to its
// canonical form with the leading receiver segment parenthesized.
func CanonicalCallsiteSymbol(symbol string) string {
	if strings.HasPrefix(symbol, "(") {
		return symbol
	}
	depth := 0
	for i := 0; i < len(symbol); i++ {
		switch symbol[i] {
		case '[', '(':
			depth++
		case ']', ')':
			depth--
		case '.':
			if depth == 0 {
				return "(" + symbol[:i] + ")" + symbol[i:]
			}
		}
	}
	return symbol
}

// CanonicalCallsite normalizes a full builder identity to its canonical form.
func CanonicalCallsite(callsite string) string {
	path, symbol, ok := splitCallsite(callsite)
	if !ok {
		return callsite
	}
	return path + ":" + CanonicalCallsiteSymbol(symbol)
}

func splitCallsite(callsite string) (path, symbol string, ok bool) {
	path, symbol, ok = strings.Cut(callsite, ":")
	if !ok || path == "" || symbol == "" || !strings.HasSuffix(path, ".go") {
		return "", "", false
	}
	return path, symbol, true
}
