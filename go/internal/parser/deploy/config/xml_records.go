// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/textutil"
)

func appendXMLResourceOrDatasource(records []variableRecord, top *xmlFrame, sourceFormat string) []variableRecord {
	jndi := textutil.FirstNonEmpty(safeJNDIName(top.jndiName), safeJNDIName(top.resName))
	dsName := sanitizeStructuralField(top.dsName)
	parts := parseConnectionURL(top.url)
	driver := textutil.FirstNonEmpty(sanitizeStructuralField(top.driver), parts.driver)
	username := safeUsername(top.username)

	lt := strings.ToLower(top.localName)
	if top.hasPass && (lt == "resource" || lt == "resourcelink" || lt == "datasource" || lt == "local-tx-datasource" || lt == "xa-datasource") {
		configKey := textutil.FirstNonEmpty(jndi, lt) + ".password"
		records, _ = appendAttributeSecretRefs(records, top.passLine, configKey, top.passVal, sourceFormat)
	}

	if isDatasourceResource(top.localName, top.resType, top.url, jndi) {
		records = append(records, variableRecord{
			line:           top.startLine,
			configKind:     ConfigKindDatasource,
			sourceFormat:   sourceFormat,
			datasourceName: textutil.FirstNonEmpty(dsName, jndi),
			jndiName:       jndi,
			driver:         driver,
			host:           parts.host,
			port:           parts.port,
			schema:         parts.schema,
			username:       username,
		})
		return records
	}

	if jndi != "" || top.resType != "" || top.factory != "" || parts.host != "" {
		records = append(records, variableRecord{
			line:         top.startLine,
			configKind:   ConfigKindJNDIResource,
			sourceFormat: sourceFormat,
			jndiName:     jndi,
			resourceType: top.resType,
			factory:      top.factory,
			host:         parts.host,
			port:         parts.port,
			schema:       parts.schema,
			username:     username,
		})
	}
	return records
}

func isDatasourceResource(tag, resType, urlStr, jndi string) bool {
	lt := strings.ToLower(tag)
	if lt == "datasource" || lt == "local-tx-datasource" || lt == "xa-datasource" {
		return true
	}
	ltype := strings.ToLower(resType)
	if strings.Contains(ltype, "datasource") {
		return true
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(urlStr)), "jdbc:") {
		return true
	}
	return strings.HasPrefix(strings.ToLower(jndi), "jdbc/")
}

func safeUsername(raw string) string {
	cleaned := sanitizeStructuralField(raw)
	if cleaned == "" {
		return ""
	}
	if strings.Contains(stripTemplateBlocks(cleaned), ":") {
		return ""
	}
	return cleaned
}

func safeJNDIName(raw string) string {
	cleaned := sanitizeStructuralField(raw)
	if cleaned == "" {
		return ""
	}
	if isColonCredentialPattern(cleaned) {
		return ""
	}
	return cleaned
}

func isColonCredentialPattern(val string) bool {
	if !strings.Contains(val, ":") {
		return false
	}
	lower := strings.ToLower(val)
	if strings.HasPrefix(lower, "java:") && strings.Contains(val, "/") {
		return false
	}
	return strings.Contains(stripTemplateBlocks(val), ":")
}

func isJNDINamePropertyKey(key string) bool {
	lk := strings.ToLower(key)
	if !strings.Contains(lk, "jndi") {
		return false
	}
	for _, tok := range splitIdentifierTokens(key) {
		switch tok {
		case "user", "username", "principal", "driver", "factory", "url":
			return false
		}
	}
	return true
}

func frameworkFromXMLName(baseName string) string {
	switch baseName {
	case "components.xml", "pages.xml":
		return "seam"
	default:
		return "servlet"
	}
}

func shortClassName(cls string) string {
	trimmed := strings.TrimSpace(cls)
	if idx := strings.LastIndexByte(trimmed, '.'); idx >= 0 && idx+1 < len(trimmed) {
		return trimmed[idx+1:]
	}
	return trimmed
}

func buildLineStarts(src []byte) []int {
	starts := []int{0}
	for i, b := range src {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func findTagStartOffset(src []byte, cursor int) int {
	if cursor < 0 {
		return 0
	}
	if cursor >= len(src) {
		return len(src)
	}
	for i := cursor; i < len(src); i++ {
		if src[i] == '<' {
			return i
		}
	}
	return cursor
}

func lineAtOffset(lineStarts []int, offset int) int {
	if offset <= 0 || len(lineStarts) == 0 {
		return 1
	}
	idx := sort.Search(len(lineStarts), func(i int) bool {
		return lineStarts[i] > offset
	})
	if idx < 1 {
		return 1
	}
	return idx
}
