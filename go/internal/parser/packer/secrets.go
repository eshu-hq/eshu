// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package packer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/parser/shared"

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
	hclInlineFnPattern      = regexp.MustCompile(`(?i)\b(vault|aws_secretsmanager|secretsmanager|env|ssm)\s*\(([^)]+)\)`)
)

type perLineNameDisambiguator struct {
	counts map[string]int
}

func newPerLineNameDisambiguator() *perLineNameDisambiguator {
	return &perLineNameDisambiguator{counts: make(map[string]int)}
}

func (d *perLineNameDisambiguator) next(line int, baseName string) string {
	if line < 1 {
		line = 1
	}
	key := fmt.Sprintf("%d|%s", line, baseName)
	d.counts[key]++
	if count := d.counts[key]; count > 1 {
		return fmt.Sprintf("%s:%d", baseName, count)
	}
	return baseName
}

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
	if call == nil || len(call.Args) == 0 {
		return
	}
	first, ok := evalLiteralString(call.Args[0])
	if !ok || strings.TrimSpace(first) == "" {
		return
	}
	args := []string{first}
	if len(call.Args) >= 2 {
		if second, ok := evalLiteralString(call.Args[1]); ok {
			args = append(args, second)
		}
	}
	fn := strings.ToLower(strings.TrimSpace(call.Name))
	emitSecretFunctionCall(fn, args, configKey, call.NameRange.Start.Line, emitter)
}

func extractInlineSecretFunctions(raw, configKey string, line int, emitter *secretRefEmitter) {
	for _, match := range hclInlineFnPattern.FindAllStringSubmatch(raw, -1) {
		if len(match) < 3 {
			continue
		}
		args := extractPositionalQuotedCommaArgs(match[2])
		if len(args) == 0 {
			continue
		}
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
		args := extractPositionalTemplateArgs(match[2])
		if len(args) == 0 {
			continue
		}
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

func extractPositionalQuotedCommaArgs(raw string) []string {
	firstRaw, rest := splitFirstComma(raw)
	first, ok := parsePackerQuotedLiteral(firstRaw)
	if !ok {
		return nil
	}
	args := []string{first}
	if rest != "" {
		secondRaw, _ := splitFirstComma(rest)
		if second, ok := parsePackerQuotedLiteral(secondRaw); ok {
			args = append(args, second)
		}
	}
	return args
}

func extractPositionalTemplateArgs(raw string) []string {
	tokens := splitSpaceTokensRespectingQuotes(raw)
	if len(tokens) == 0 {
		return nil
	}
	first, ok := parsePackerQuotedLiteral(tokens[0])
	if !ok {
		return nil
	}
	args := []string{first}
	if len(tokens) >= 2 {
		if second, ok := parsePackerQuotedLiteral(tokens[1]); ok {
			args = append(args, second)
		}
	}
	return args
}

func splitFirstComma(raw string) (string, string) {
	var quote byte
	escaped := false
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if escaped {
			escaped = false
			continue
		}
		if quote != 0 {
			if ch == '\\' && quote != '`' {
				escaped = true
				continue
			}
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '`', '\'', '"':
			quote = ch
		case ',':
			return strings.TrimSpace(raw[:i]), strings.TrimSpace(raw[i+1:])
		}
	}
	return strings.TrimSpace(raw), ""
}

func splitSpaceTokensRespectingQuotes(raw string) []string {
	var out []string
	i := 0
	for i < len(raw) {
		for i < len(raw) && (raw[i] == ' ' || raw[i] == '\t') {
			i++
		}
		if i >= len(raw) {
			break
		}
		start := i
		var quote byte
		escaped := false
		for i < len(raw) {
			ch := raw[i]
			if escaped {
				escaped = false
				i++
				continue
			}
			if quote != 0 {
				if ch == '\\' && quote != '`' {
					escaped = true
					i++
					continue
				}
				if ch == quote {
					quote = 0
				}
				i++
				continue
			}
			if ch == ' ' || ch == '\t' {
				break
			}
			if ch == '`' || ch == '\'' || ch == '"' {
				quote = ch
			}
			i++
		}
		out = append(out, raw[start:i])
	}
	return out
}

func parsePackerQuotedLiteral(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 2 {
		return "", false
	}
	quote := trimmed[0]
	if quote != '`' && quote != '\'' && quote != '"' {
		return "", false
	}
	var out strings.Builder
	escaped := false
	for i := 1; i < len(trimmed); i++ {
		ch := trimmed[i]
		if escaped {
			out.WriteByte(ch)
			escaped = false
			continue
		}
		if ch == '\\' && quote != '`' {
			escaped = true
			continue
		}
		if ch == quote {
			if i != len(trimmed)-1 {
				return "", false
			}
			return out.String(), true
		}
		out.WriteByte(ch)
	}
	return "", false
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
	return shared.IsSecretKeyName(key)
}
