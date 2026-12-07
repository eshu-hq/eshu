// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

const (
	sourceFormatPackerHCL  = "packer_hcl"
	sourceFormatPackerJSON = "packer_json"
)

var (
	// Legacy Packer JSON template functions:
	// {{ vault `secret/data/db` `password` }}, {{ env `AWS_SECRET` }},
	// {{ aws_secretsmanager `prod/db` `password` }}, {{ ssm `/prod/db/pass` }}.
	legacyTemplateFnPattern = regexp.MustCompile(`(?i)\{\{\s*(vault|aws_secretsmanager|secretsmanager|env|ssm)\s+([^}]+)\}\}`)
	legacyArgTokenPattern   = regexp.MustCompile("`([^`]*)`|\"([^\"]*)\"|'([^']*)'")
	hclInlineFnPattern      = regexp.MustCompile(`(?i)\b(vault|aws_secretsmanager|secretsmanager|env|ssm)\s*\(([^)]+)\)`)
)

type secretRefEmitter struct {
	sourceFormat string
	lang         string
	rows         []map[string]any
	perLineName  map[string]int
	seenExact    map[string]struct{}
}

func newSecretRefEmitter(sourceFormat, lang string) *secretRefEmitter {
	return &secretRefEmitter{
		sourceFormat: sourceFormat,
		lang:         lang,
		perLineName:  make(map[string]int),
		seenExact:    make(map[string]struct{}),
	}
}

func (e *secretRefEmitter) add(provider, keyName, refPath, configKey string, line int) {
	provider = strings.TrimSpace(provider)
	keyName = strings.TrimSpace(keyName)
	refPath = strings.TrimSpace(refPath)
	configKey = strings.TrimSpace(configKey)
	if provider == "" || keyName == "" {
		return
	}
	if line < 1 {
		line = 1
	}
	if refPath == "" {
		refPath = keyName
	}
	if configKey == "" {
		configKey = keyName
	}

	exactKey := fmt.Sprintf("%d|%s|%s|%s|%s", line, provider, keyName, refPath, configKey)
	if _, ok := e.seenExact[exactKey]; ok {
		return
	}
	e.seenExact[exactKey] = struct{}{}

	baseName := fmt.Sprintf("secret_reference:%s:%s", provider, keyName)
	lineKey := fmt.Sprintf("%d|%s", line, baseName)
	e.perLineName[lineKey]++
	name := baseName
	if count := e.perLineName[lineKey]; count > 1 {
		name = fmt.Sprintf("%s:%d", baseName, count)
	}

	e.rows = append(e.rows, map[string]any{
		"name":                  name,
		"config_kind":           "secret_reference",
		"provider":              provider,
		"key_name":              keyName,
		"ref_path":              refPath,
		"config_key":            configKey,
		"source_format":         e.sourceFormat,
		"line_number":           line,
		"source_cache_withheld": true,
		"lang":                  e.lang,
	})
}

func extractHCLSecretExpr(expr hclsyntax.Expression, configKey string, emitter *secretRefEmitter) {
	if expr == nil {
		return
	}
	switch typed := expr.(type) {
	case *hclsyntax.FunctionCallExpr:
		emitHCLSecretFunction(typed, configKey, emitter)
		for _, arg := range typed.Args {
			extractHCLSecretExpr(arg, configKey, emitter)
		}
	case *hclsyntax.TemplateExpr:
		for _, part := range typed.Parts {
			extractHCLSecretExpr(part, configKey, emitter)
		}
		if str, ok := evalLiteralString(typed); ok {
			extractInlineSecretFunctions(str, configKey, typed.Range().Start.Line, emitter)
		}
	case *hclsyntax.TemplateWrapExpr:
		extractHCLSecretExpr(typed.Wrapped, configKey, emitter)
	case *hclsyntax.TupleConsExpr:
		for _, item := range typed.Exprs {
			extractHCLSecretExpr(item, configKey, emitter)
		}
	case *hclsyntax.ObjectConsExpr:
		for _, item := range typed.Items {
			childKey := configKey
			if k, ok := evalLiteralString(item.KeyExpr); ok && k != "" {
				if childKey != "" {
					childKey = childKey + "." + k
				} else {
					childKey = k
				}
			}
			extractHCLSecretExpr(item.ValueExpr, childKey, emitter)
		}
	case *hclsyntax.ConditionalExpr:
		extractHCLSecretExpr(typed.Condition, configKey, emitter)
		extractHCLSecretExpr(typed.TrueResult, configKey, emitter)
		extractHCLSecretExpr(typed.FalseResult, configKey, emitter)
	case *hclsyntax.ParenthesesExpr:
		extractHCLSecretExpr(typed.Expression, configKey, emitter)
	case *hclsyntax.LiteralValueExpr:
		if str, ok := evalLiteralString(typed); ok {
			extractInlineSecretFunctions(str, configKey, typed.Range().Start.Line, emitter)
		}
	}
}

func emitHCLSecretFunction(call *hclsyntax.FunctionCallExpr, configKey string, emitter *secretRefEmitter) {
	if call == nil {
		return
	}
	fn := strings.ToLower(strings.TrimSpace(call.Name))
	args := make([]string, 0, len(call.Args))
	for _, arg := range call.Args {
		if str, ok := evalLiteralString(arg); ok {
			args = append(args, str)
		}
	}
	emitSecretFunctionCall(fn, args, configKey, call.NameRange.Start.Line, emitter)
}

func extractInlineSecretFunctions(raw, configKey string, line int, emitter *secretRefEmitter) {
	for _, match := range hclInlineFnPattern.FindAllStringSubmatch(raw, -1) {
		if len(match) < 3 {
			continue
		}
		args := extractTokenArgs(match[2])
		emitSecretFunctionCall(strings.ToLower(match[1]), args, configKey, line, emitter)
	}
}

func extractLegacyJSONSecretTemplates(raw, configKey string, line int, emitter *secretRefEmitter) {
	if !strings.Contains(raw, "{{") {
		return
	}
	for _, match := range legacyTemplateFnPattern.FindAllStringSubmatch(raw, -1) {
		if len(match) < 3 {
			continue
		}
		args := extractTokenArgs(match[2])
		emitSecretFunctionCall(strings.ToLower(match[1]), args, configKey, line, emitter)
	}
}

func emitSecretFunctionCall(fn string, args []string, configKey string, line int, emitter *secretRefEmitter) {
	if len(args) == 0 {
		return
	}
	first := strings.TrimSpace(args[0])
	if first == "" {
		return
	}
	second := ""
	if len(args) >= 2 {
		second = strings.TrimSpace(args[1])
	}
	switch fn {
	case "vault":
		keyName := second
		if keyName == "" {
			keyName = lastSegment(first, "/")
		}
		emitter.add("vault", keyName, first, configKey, line)
	case "aws_secretsmanager", "secretsmanager":
		keyName := second
		if keyName == "" {
			keyName = lastSegment(first, "/")
		}
		emitter.add("aws_secretsmanager", keyName, first, configKey, line)
	case "ssm":
		keyName := second
		if keyName == "" {
			keyName = lastSegment(first, "/")
		}
		emitter.add("ssm", keyName, first, configKey, line)
	case "env":
		emitter.add("env", first, "env:"+first, configKey, line)
	}
}

func extractTokenArgs(raw string) []string {
	matches := legacyArgTokenPattern.FindAllStringSubmatch(raw, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		for _, candidate := range m[1:] {
			if candidate != "" {
				out = append(out, candidate)
				break
			}
		}
	}
	return out
}

func evalLiteralString(expr hclsyntax.Expression) (string, bool) {
	if expr == nil {
		return "", false
	}
	val, diags := expr.Value(nil)
	if diags.HasErrors() || !val.IsKnown() || val.IsNull() || !val.Type().Equals(cty.String) {
		return "", false
	}
	return val.AsString(), true
}

func evalLiteralBool(expr hclsyntax.Expression) (bool, bool) {
	if expr == nil {
		return false, false
	}
	val, diags := expr.Value(nil)
	if diags.HasErrors() || !val.IsKnown() || val.IsNull() || !val.Type().Equals(cty.Bool) {
		return false, false
	}
	return val.True(), true
}

func evalLiteralStringList(expr hclsyntax.Expression) []string {
	if expr == nil {
		return nil
	}
	tuple, ok := expr.(*hclsyntax.TupleConsExpr)
	if !ok {
		if str, ok := evalLiteralString(expr); ok {
			return []string{str}
		}
		return nil
	}
	out := make([]string, 0, len(tuple.Exprs))
	for _, item := range tuple.Exprs {
		if str, ok := evalLiteralString(item); ok {
			out = append(out, str)
		}
	}
	return out
}

func lastSegment(value, sep string) string {
	trimmed := strings.Trim(strings.TrimSpace(value), sep)
	if trimmed == "" {
		return ""
	}
	if idx := strings.LastIndex(trimmed, sep); idx >= 0 && idx+len(sep) < len(trimmed) {
		return trimmed[idx+len(sep):]
	}
	return trimmed
}

func isSecretKeyName(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	for _, token := range []string{
		"password", "passwd", "secret", "token", "api_key", "apikey",
		"private_key", "access_key", "credential", "auth_key", "passphrase",
		"keystore_pass", "truststore_pass", "vault_pass", "signing_key",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}
