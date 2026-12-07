// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ansible

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	yamlv3 "gopkg.in/yaml.v3"
)

const ansibleSourceFormat = "ansible_yaml"

var (
	lookupCallPattern = regexp.MustCompile(`(?i)\b(?:lookup|query)\s*\(\s*(?:'([^']+)'|"([^"]+)")\s*,\s*([^)]+)\)`)
	quotedArgPattern  = regexp.MustCompile(`'([^']*)'|"([^"]*)"`)
)

type secretRefEmitter struct {
	rows        []map[string]any
	perLineName map[string]int
	seenExact   map[string]struct{}
}

func newSecretRefEmitter() *secretRefEmitter {
	return &secretRefEmitter{
		perLineName: make(map[string]int),
		seenExact:   make(map[string]struct{}),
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
		"source_format":         ansibleSourceFormat,
		"line_number":           line,
		"source_cache_withheld": true,
		"lang":                  "yaml",
	})
}

func wholeFileVaultSecretRow(path string) map[string]any {
	emitter := newSecretRefEmitter()
	base := filepath.Base(path)
	if strings.TrimSpace(base) == "" || base == "." {
		base = "vault.yml"
	}
	emitter.add("ansible_vault", base, filepath.ToSlash(path), "$ANSIBLE_VAULT", 1)
	return emitter.rows[0]
}

func extractNodeSecrets(node *yamlv3.Node, keyPath string, emitter *secretRefEmitter) {
	if node == nil {
		return
	}
	switch node.Kind {
	case yamlv3.DocumentNode:
		for _, child := range node.Content {
			extractNodeSecrets(child, keyPath, emitter)
		}
	case yamlv3.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			kNode, vNode := node.Content[i], node.Content[i+1]
			key := strings.TrimSpace(kNode.Value)
			nextPath := key
			if keyPath != "" && key != "" {
				nextPath = keyPath + "." + key
			} else if key == "" {
				nextPath = keyPath
			}

			if isInlineVaultNode(vNode) {
				line := kNode.Line
				if line < 1 {
					line = vNode.Line
				}
				leaf := key
				if leaf == "" {
					leaf = "vault"
				}
				emitter.add("ansible_vault", leaf, nextPath, nextPath, line)
				continue
			}

			extractNodeSecrets(vNode, nextPath, emitter)
		}
	case yamlv3.SequenceNode:
		for _, item := range node.Content {
			if isInlineVaultNode(item) {
				leaf := lastSegment(keyPath, ".")
				if leaf == "" {
					leaf = "vault"
				}
				emitter.add("ansible_vault", leaf, keyPath, keyPath, item.Line)
				continue
			}
			extractNodeSecrets(item, keyPath, emitter)
		}
	case yamlv3.ScalarNode:
		if isInlineVaultNode(node) {
			leaf := lastSegment(keyPath, ".")
			if leaf == "" {
				leaf = "vault"
			}
			emitter.add("ansible_vault", leaf, keyPath, keyPath, node.Line)
			return
		}
		extractLookupSecrets(node.Value, keyPath, node.Line, emitter)
	case yamlv3.AliasNode:
		// Never expand aliases into duplicate secret references.
	}
}

func isInlineVaultNode(node *yamlv3.Node) bool {
	if node == nil || node.Kind != yamlv3.ScalarNode {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(node.Tag), "!vault") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(node.Value), ansibleVaultHeader)
}

func extractLookupSecrets(raw, configKey string, line int, emitter *secretRefEmitter) {
	if !strings.Contains(strings.ToLower(raw), "lookup") && !strings.Contains(strings.ToLower(raw), "query") {
		return
	}
	for _, match := range lookupCallPattern.FindAllStringSubmatch(raw, -1) {
		if len(match) < 4 {
			continue
		}
		plugin := strings.ToLower(strings.TrimSpace(firstNonEmpty(match[1], match[2])))
		argsRaw := match[3]
		provider, keyName, refPath, ok := parseLookupPluginArgs(plugin, argsRaw)
		if !ok {
			continue
		}
		emitter.add(provider, keyName, refPath, configKey, line)
	}
}

func parseLookupPluginArgs(plugin, argsRaw string) (provider, keyName, refPath string, ok bool) {
	quoted := extractQuotedArgs(argsRaw)
	if len(quoted) == 0 {
		return "", "", "", false
	}
	firstArg := strings.TrimSpace(quoted[0])
	if firstArg == "" {
		return "", "", "", false
	}

	switch plugin {
	case "hashicorp_vault", "community.hashi_vault.hashi_vault", "hashi_vault":
		refPath, keyName = parseHashiVaultRef(firstArg)
		if refPath == "" {
			return "", "", "", false
		}
		return "vault", keyName, refPath, true
	case "amazon.aws.aws_ssm", "aws_ssm", "amazon.aws.ssm_parameter", "ssm_parameter":
		refPath = firstArg
		keyName = lastSegment(refPath, "/")
		if keyName == "" {
			keyName = refPath
		}
		return "ssm", keyName, refPath, true
	case "amazon.aws.aws_secret", "aws_secret", "amazon.aws.secretsmanager_secret", "secretsmanager_secret":
		refPath, keyName = parseAWSSecretRef(firstArg)
		if refPath == "" {
			return "", "", "", false
		}
		return "aws_secretsmanager", keyName, refPath, true
	case "env":
		keyName = firstArg
		return "env", keyName, "env:" + keyName, true
	default:
		return "", "", "", false
	}
}

func extractQuotedArgs(raw string) []string {
	matches := quotedArgPattern.FindAllStringSubmatch(raw, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		if len(m) >= 3 {
			if m[1] != "" {
				out = append(out, m[1])
			} else {
				out = append(out, m[2])
			}
		}
	}
	return out
}

func parseHashiVaultRef(arg string) (refPath, keyName string) {
	// Support both `secret=secret/data/prod/db:password token=...` and bare
	// `secret/data/prod/db:password`. Never retain token/password/auth params.
	fields := strings.Fields(arg)
	target := ""
	for _, field := range fields {
		lower := strings.ToLower(field)
		if strings.HasPrefix(lower, "secret=") {
			target = field[len("secret="):]
			break
		}
	}
	if target == "" && len(fields) > 0 && !strings.Contains(fields[0], "=") {
		target = fields[0]
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ""
	}
	if pathPart, keyPart, hasColon := strings.Cut(target, ":"); hasColon && strings.TrimSpace(keyPart) != "" {
		return strings.TrimSpace(pathPart), strings.TrimSpace(keyPart)
	}
	key := lastSegment(target, "/")
	if key == "" {
		key = target
	}
	return target, key
}

func parseAWSSecretRef(arg string) (refPath, keyName string) {
	// Support `prod/db.password`, `prod/db:password`, or `prod/db`.
	trimmed := strings.TrimSpace(arg)
	if trimmed == "" {
		return "", ""
	}
	if pathPart, keyPart, hasColon := strings.Cut(trimmed, ":"); hasColon && strings.TrimSpace(keyPart) != "" {
		return strings.TrimSpace(pathPart), strings.TrimSpace(keyPart)
	}
	if dotIdx := strings.LastIndex(trimmed, "."); dotIdx > strings.LastIndex(trimmed, "/") && dotIdx+1 < len(trimmed) {
		return trimmed[:dotIdx], trimmed[dotIdx+1:]
	}
	key := lastSegment(trimmed, "/")
	if key == "" {
		key = trimmed
	}
	return trimmed, key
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
