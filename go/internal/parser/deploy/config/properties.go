// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"bytes"
	"sort"
	"strings"
)

type propertyEntry struct {
	line int
	key  string
	val  string
}

type dsGroup struct {
	firstLine      int
	groupID        string
	datasourceName string
	jndiName       string
	driver         string
	url            string
	username       string
}

type jndiGroup struct {
	firstLine    int
	jndiName     string
	resourceType string
	factory      string
	providerURL  string
	username     string
}

func parsePropertiesDocument(src []byte, sourceFormat string) ([]variableRecord, bool) {
	if bytes.IndexByte(src, 0) >= 0 {
		return nil, false
	}

	entries := scanPropertiesLines(src)
	if len(entries) == 0 {
		return nil, true
	}

	var records []variableRecord
	dsGroups := map[string]*dsGroup{}
	var jndi *jndiGroup

	for _, entry := range entries {
		records, jndi = applyPropertyEntry(entry, sourceFormat, records, dsGroups, jndi)
	}

	records = appendPropertyDatasourceRecords(records, dsGroups, sourceFormat)
	records = appendPropertyJNDIRecord(records, jndi, sourceFormat)
	return records, true
}

func applyPropertyEntry(
	entry propertyEntry,
	sourceFormat string,
	records []variableRecord,
	dsGroups map[string]*dsGroup,
	jndi *jndiGroup,
) ([]variableRecord, *jndiGroup) {
	key := strings.TrimSpace(entry.key)
	val := strings.TrimSpace(entry.val)
	if key == "" {
		return records, jndi
	}

	refs, isSecret := inspectValue(key, val, sourceFormat)
	for _, ref := range refs {
		records = append(records, variableRecord{
			line:         entry.line,
			configKind:   ConfigKindSecretReference,
			sourceFormat: sourceFormat,
			provider:     ref.provider,
			keyName:      ref.keyName,
			refPath:      ref.refPath,
			configKey:    key,
		})
	}

	if group, field, ok := classifyDatasourceProperty(key); ok {
		applyDatasourceField(dsGroups, group, field, val, entry.line, isSecret)
		return records, jndi
	}

	lk := strings.ToLower(key)
	if strings.HasPrefix(lk, "java.naming.") {
		return records, applyJavaNamingProperty(jndi, lk, val, entry.line, isSecret)
	}

	if (strings.HasSuffix(lk, ".jndi-name") || strings.HasSuffix(lk, ".jndiname")) && !isSecret {
		records = append(records, variableRecord{
			line:         entry.line,
			configKind:   ConfigKindJNDIResource,
			sourceFormat: sourceFormat,
			jndiName:     sanitizeField(val),
			resourceType: "javax.naming.Reference",
		})
		return records, jndi
	}

	if (lk == "server.servlet.context-path" || lk == "spring.mvc.servlet.path" || lk == "spring.jersey.application-path") && !isSecret {
		if cleanPath := sanitizeField(val); cleanPath != "" {
			records = append(records, variableRecord{
				line:            entry.line,
				configKind:      ConfigKindServletDeclaration,
				sourceFormat:    sourceFormat,
				servletName:     key,
				urlPattern:      cleanPath,
				framework:       "spring",
				declarationKind: DeclarationKindFramework,
			})
		}
	}
	return records, jndi
}

func applyDatasourceField(dsGroups map[string]*dsGroup, group, field, val string, line int, isSecret bool) {
	ds, ok := dsGroups[group]
	if !ok {
		ds = &dsGroup{firstLine: line, groupID: group}
		dsGroups[group] = ds
	}
	if group != "default" && group != "hibernate" && group != "jdbc" && group != "database" &&
		group != "datasource" && group != "jpa" && ds.datasourceName == "" {
		ds.datasourceName = strings.TrimPrefix(group, "spring.")
	}
	switch field {
	case "url":
		// Safe to store for structural host/port/schema extraction only:
		// parseConnectionURL strips all userinfo and query/semicolon parameters
		// and sanitizes every extracted component before emission.
		ds.url = val
	case "driver":
		if !isSecret {
			ds.driver = sanitizeField(val)
		}
	case "username":
		if !isSecret || containsOnlyNonSecretTemplate(val) {
			ds.username = safeUsername(val)
		}
	case "jndi_name":
		if !isSecret {
			ds.jndiName = sanitizeField(val)
		}
	case "name":
		if !isSecret {
			ds.datasourceName = sanitizeField(val)
		}
	}
}

func applyJavaNamingProperty(jndi *jndiGroup, lk, val string, line int, isSecret bool) *jndiGroup {
	if jndi == nil {
		jndi = &jndiGroup{firstLine: line, resourceType: "javax.naming.Context"}
	}
	switch lk {
	case "java.naming.factory.initial":
		if !isSecret {
			jndi.factory = sanitizeField(val)
		}
	case "java.naming.provider.url":
		if !isSecret {
			jndi.providerURL = val
		}
	case "java.naming.security.principal":
		if !isSecret {
			jndi.username = safeUsername(val)
		}
	}
	return jndi
}

func appendPropertyDatasourceRecords(records []variableRecord, dsGroups map[string]*dsGroup, sourceFormat string) []variableRecord {
	groupKeys := make([]string, 0, len(dsGroups))
	for k := range dsGroups {
		groupKeys = append(groupKeys, k)
	}
	sort.Strings(groupKeys)
	for _, k := range groupKeys {
		ds := dsGroups[k]
		parts := parseConnectionURL(ds.url)
		driver := firstNonEmpty(ds.driver, parts.driver)
		if ds.url == "" && ds.jndiName == "" && ds.driver == "" && ds.datasourceName == "" {
			continue
		}
		records = append(records, variableRecord{
			line:           ds.firstLine,
			configKind:     ConfigKindDatasource,
			sourceFormat:   sourceFormat,
			datasourceName: firstNonEmpty(ds.datasourceName, ds.jndiName),
			jndiName:       ds.jndiName,
			driver:         driver,
			host:           parts.host,
			port:           parts.port,
			schema:         parts.schema,
			username:       ds.username,
		})
	}
	return records
}

func appendPropertyJNDIRecord(records []variableRecord, jndi *jndiGroup, sourceFormat string) []variableRecord {
	if jndi == nil || (jndi.factory == "" && jndi.providerURL == "" && jndi.username == "") {
		return records
	}
	parts := parseConnectionURL(jndi.providerURL)
	return append(records, variableRecord{
		line:         jndi.firstLine,
		configKind:   ConfigKindJNDIResource,
		sourceFormat: sourceFormat,
		jndiName:     firstNonEmpty(jndi.jndiName, parts.host, "default"),
		resourceType: jndi.resourceType,
		factory:      jndi.factory,
		host:         parts.host,
		port:         parts.port,
		schema:       parts.schema,
		username:     jndi.username,
	})
}

func containsOnlyNonSecretTemplate(val string) bool {
	if strings.Contains(val, "__ESHU_REF_") || strings.Contains(val, "__ESHU_REDACTED__") {
		return false
	}
	return !hasSecretToken(val)
}

func classifyDatasourceProperty(key string) (group, field string, ok bool) {
	lk := strings.ToLower(strings.TrimSpace(key))
	switch {
	case strings.HasPrefix(lk, "spring.datasource."):
		rest := lk[len("spring.datasource."):]
		if f, matched := matchDatasourceField(rest); matched {
			return "default", f, true
		}
		if dot := strings.IndexByte(rest, '.'); dot > 0 {
			alias := rest[:dot]
			sub := rest[dot+1:]
			if alias == "hikari" || alias == "tomcat" || alias == "dbcp2" || alias == "oracleucp" {
				if f, matched := matchDatasourceField(sub); matched {
					return "default", f, true
				}
			} else if f, matched := matchDatasourceField(sub); matched {
				return "spring." + alias, f, true
			}
		}
	case strings.HasPrefix(lk, "hibernate.connection."):
		if f, matched := matchDatasourceField(lk[len("hibernate.connection."):]); matched {
			return "hibernate", f, true
		}
	case strings.HasPrefix(lk, "jdbc."):
		if f, matched := matchDatasourceField(lk[len("jdbc."):]); matched {
			return "jdbc", f, true
		}
	case strings.HasPrefix(lk, "database."):
		if f, matched := matchDatasourceField(lk[len("database."):]); matched {
			return "database", f, true
		}
	case strings.HasPrefix(lk, "datasource."):
		if f, matched := matchDatasourceField(lk[len("datasource."):]); matched {
			return "datasource", f, true
		}
	case strings.HasPrefix(lk, "javax.persistence.jdbc."):
		if f, matched := matchDatasourceField(lk[len("javax.persistence.jdbc."):]); matched {
			return "jpa", f, true
		}
	case strings.HasPrefix(lk, "jakarta.persistence.jdbc."):
		if f, matched := matchDatasourceField(lk[len("jakarta.persistence.jdbc."):]); matched {
			return "jpa", f, true
		}
	}
	return "", "", false
}

func matchDatasourceField(sub string) (string, bool) {
	switch sub {
	case "url", "jdbc-url", "jdbcurl", "hikari.jdbc-url", "tomcat.url":
		return "url", true
	case "driver-class-name", "driver_class", "driver", "driverclassname", "hikari.driver-class-name":
		return "driver", true
	case "username", "user", "hikari.username":
		return "username", true
	case "jndi-name", "jndiname", "datasource":
		return "jndi_name", true
	case "name":
		return "name", true
	case "password", "hikari.password":
		return "password", true
	default:
		return "", false
	}
}

func scanPropertiesLines(src []byte) []propertyEntry {
	lines := strings.Split(strings.ReplaceAll(string(src), "\r\n", "\n"), "\n")
	var out []propertyEntry
	var buf strings.Builder
	logicalStart := 0
	continuing := false

	for idx, rawLine := range lines {
		lineNum := idx + 1
		if !continuing {
			trimmedLead := strings.TrimLeft(rawLine, " \t\f")
			if trimmedLead == "" || strings.HasPrefix(trimmedLead, "#") || strings.HasPrefix(trimmedLead, "!") {
				continue
			}
			logicalStart = lineNum
			buf.Reset()
			rawLine = trimmedLead
		} else {
			rawLine = strings.TrimLeft(rawLine, " \t\f")
		}

		if hasTrailingOddBackslashes(rawLine) {
			buf.WriteString(rawLine[:len(rawLine)-1])
			continuing = true
			continue
		}

		buf.WriteString(rawLine)
		continuing = false
		k, v := splitPropertyKeyVal(buf.String())
		if k != "" {
			out = append(out, propertyEntry{line: logicalStart, key: k, val: v})
		}
	}
	if continuing && buf.Len() > 0 {
		k, v := splitPropertyKeyVal(buf.String())
		if k != "" {
			out = append(out, propertyEntry{line: logicalStart, key: k, val: v})
		}
	}
	return out
}

func hasTrailingOddBackslashes(s string) bool {
	count := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func splitPropertyKeyVal(line string) (string, string) {
	escaped := false
	sepIdx := -1
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' {
			escaped = true
			continue
		}
		if ch == '=' || ch == ':' || ch == ' ' || ch == '\t' || ch == '\f' {
			sepIdx = i
			break
		}
	}
	if sepIdx <= 0 {
		return strings.TrimSpace(line), ""
	}
	key := strings.TrimSpace(line[:sepIdx])
	rest := strings.TrimLeft(line[sepIdx:], " \t\f")
	if strings.HasPrefix(rest, "=") || strings.HasPrefix(rest, ":") {
		rest = strings.TrimLeft(rest[1:], " \t\f")
	}
	return key, rest
}
