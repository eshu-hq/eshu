// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfconfig

import (
	"fmt"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	hcljson "github.com/hashicorp/hcl/v2/json"
	"github.com/zclconf/go-cty/cty"
)

// configSuffixes are the Terraform and OpenTofu configuration file suffixes.
// Variable files (.tfvars), Terragrunt files, and lock files hold no resource
// blocks and are not configuration files here.
var configSuffixes = []string{".tf", ".tofu", ".tf.json", ".tofu.json"}

// metaArguments are resource arguments Terraform itself interprets. They are
// never provider attributes, so they never become literals (the parser's
// terraform_resources rows omit them the same way).
var metaArguments = map[string]struct{}{
	"count":      {},
	"depends_on": {},
	"for_each":   {},
	"provider":   {},
}

var (
	rootSchema = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{
		{Type: "resource", LabelNames: []string{"type", "name"}},
		{Type: "terraform"},
	}}
	resourceSchema  = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "metadata"}}}
	terraformSchema = &hcl.BodySchema{Blocks: []hcl.BlockHeaderSchema{{Type: "required_providers"}}}
)

// IsConfigPath reports whether path names a Terraform or OpenTofu
// configuration file: .tf, .tofu, .tf.json, or .tofu.json (case-insensitive).
func IsConfigPath(path string) bool {
	lower := strings.ToLower(path)
	for _, suffix := range configSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

// Parse reads the resource blocks and same-file required_providers of one
// configuration file. Files ending in .json use the HCL JSON syntax; every
// other file uses native HCL syntax. Each call builds its own parser state, so
// Parse is safe for concurrent use and retains nothing between calls. A syntax
// error returns a wrapped hcl.Diagnostics error and an empty File.
func Parse(path string, src []byte) (File, error) {
	var (
		parsed *hcl.File
		diags  hcl.Diagnostics
	)
	if strings.HasSuffix(strings.ToLower(path), ".json") {
		parsed, diags = hcljson.Parse(src, path)
	} else {
		parsed, diags = hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	}
	if diags.HasErrors() {
		return File{}, fmt.Errorf("parse terraform configuration %q: %w", path, diags)
	}
	content, _, diags := parsed.Body.PartialContent(rootSchema)
	if diags.HasErrors() {
		return File{}, fmt.Errorf("decode terraform configuration %q: %w", path, diags)
	}

	var file File
	for _, block := range content.Blocks {
		switch block.Type {
		case "resource":
			file.Resources = append(file.Resources, readResource(block))
		case "terraform":
			readRequiredProviders(block.Body, &file)
		}
	}
	return file, nil
}

func readResource(block *hcl.Block) Resource {
	res := Resource{Type: block.Labels[0], Name: block.Labels[1]}
	literals := map[string]string{}

	// Diagnostics are dropped on purpose: a native body with nested blocks
	// (spec, lifecycle) reports "Unexpected block" from JustAttributes while
	// still returning every attribute, and a missing value simply stays out
	// of literals.
	content, remain, _ := block.Body.PartialContent(resourceSchema)
	attrs, _ := remain.JustAttributes()
	for name, attr := range attrs {
		if name == "provider" {
			res.ProviderLocalName = providerLocalName(attr.Expr)
		}
		if _, meta := metaArguments[name]; meta {
			continue
		}
		if value, ok := literalString(attr.Expr); ok {
			literals[name] = value
		}
	}
	if len(content.Blocks) > 0 {
		metadata, _ := content.Blocks[0].Body.JustAttributes()
		for name, attr := range metadata {
			if value, ok := literalString(attr.Expr); ok {
				literals["metadata."+name] = value
			}
		}
	}
	if len(literals) > 0 {
		res.Literals = literals
	}
	return res
}

func readRequiredProviders(body hcl.Body, file *File) {
	content, _, _ := body.PartialContent(terraformSchema)
	for _, block := range content.Blocks {
		attrs, _ := block.Body.JustAttributes()
		for local, attr := range attrs {
			req, ok := providerRequirement(attr.Expr)
			if !ok {
				continue
			}
			if file.RequiredProviders == nil {
				file.RequiredProviders = map[string]ProviderRequirement{}
			}
			file.RequiredProviders[local] = req
		}
	}
}

// providerRequirement reads `{ source = "...", version = "..." }` or the
// legacy bare version-constraint string.
func providerRequirement(expr hcl.Expression) (ProviderRequirement, bool) {
	if version, ok := literalString(expr); ok {
		return ProviderRequirement{Version: version}, true
	}
	pairs, diags := hcl.ExprMap(expr)
	if diags.HasErrors() {
		return ProviderRequirement{}, false
	}
	var req ProviderRequirement
	for _, pair := range pairs {
		value, ok := literalString(pair.Value)
		if !ok {
			continue
		}
		switch objectKey(pair.Key) {
		case "source":
			req.Source = value
		case "version":
			req.Version = value
		}
	}
	return req, req != ProviderRequirement{}
}

func objectKey(expr hcl.Expression) string {
	if keyword := hcl.ExprAsKeyword(expr); keyword != "" {
		return keyword
	}
	key, _ := literalString(expr)
	return key
}

// literalString returns the value of an expression that is a plain string
// with no variable reference, function call, or other computed part.
func literalString(expr hcl.Expression) (string, bool) {
	if len(expr.Variables()) > 0 {
		return "", false
	}
	value, diags := expr.Value(nil)
	if diags.HasErrors() || value.IsNull() || !value.IsWhollyKnown() || !value.Type().Equals(cty.String) {
		return "", false
	}
	raw := value.AsString()
	// hcl/json skips template parsing when EvalContext is nil, returning raw
	// "${...}" / "$${...}" text for variable-free templates such as
	// "${upper(\"x\")}" or "${jsonencode(...)}". Re-parse non-native strings
	// through hclsyntax.ParseTemplate so JSON matches native HCL.
	if _, native := expr.(hclsyntax.Expression); !native {
		tmpl, parseDiags := hclsyntax.ParseTemplate([]byte(raw), expr.Range().Filename, expr.Range().Start)
		if parseDiags.HasErrors() || len(tmpl.Variables()) > 0 {
			return "", false
		}
		evaluated, evalDiags := tmpl.Value(nil)
		if evalDiags.HasErrors() || evaluated.IsNull() || !evaluated.IsWhollyKnown() || !evaluated.Type().Equals(cty.String) {
			return "", false
		}
		raw = evaluated.AsString()
	}
	text := strings.TrimSpace(raw)
	return text, text != ""
}

// providerLocalName returns "aws" for provider = aws or provider = aws.west
// (and the JSON string forms of both).
func providerLocalName(expr hcl.Expression) string {
	traversal, diags := hcl.AbsTraversalForExpr(expr)
	if diags.HasErrors() || len(traversal) == 0 {
		return ""
	}
	return traversal.RootName()
}
