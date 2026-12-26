// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"bytes"
	"encoding/xml"
	"io"
	"path"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/textutil"
)

type xmlFrame struct {
	localName string
	startLine int
	attrs     map[string]string
	text      strings.Builder
	kvName    string
	kvValue   string
	kvLine    int
	resName   string
	resType   string
	factory   string
	driver    string
	url       string
	username  string
	dsName    string
	jndiName  string
	sName     string
	sClass    string
	patterns  []string
	viewID    string
	action    string
	hasPass   bool
	passVal   string
	passLine  int
}

func parseXMLDocument(filePath string, src []byte, sourceFormat string) ([]variableRecord, bool) {
	if bytes.IndexByte(src, 0) >= 0 {
		return nil, false
	}

	lineStarts := buildLineStarts(src)
	dec := xml.NewDecoder(bytes.NewReader(src))
	dec.Strict = true

	var stack []*xmlFrame
	var records []variableRecord
	servlets := map[string]*variableRecord{}
	filters := map[string]*variableRecord{}
	servletOrder := make([]string, 0)
	filterOrder := make([]string, 0)
	servletMappings := map[string][]string{}
	filterMappings := map[string][]string{}
	baseName := strings.ToLower(path.Base(filePath))

	for {
		tokStart := int(dec.InputOffset())
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			// Fail safe with zero partial entities on malformed XML.
			return nil, false
		}

		switch node := tok.(type) {
		case xml.StartElement:
			tagOffset := findTagStartOffset(src, tokStart)
			line := lineAtOffset(lineStarts, tagOffset)
			attrs := make(map[string]string, len(node.Attr))
			for _, attr := range node.Attr {
				attrs[attr.Name.Local] = attr.Value
			}
			frame := &xmlFrame{
				localName: node.Name.Local,
				startLine: line,
				attrs:     attrs,
			}
			initFrameFromAttrs(frame, attrs)
			skipValueAttr := shouldSkipValueAttrScan(frame.localName, frame.kvName)
			for _, attr := range node.Attr {
				if skipValueAttr && strings.EqualFold(attr.Name.Local, "value") {
					continue
				}
				configKey := node.Name.Local + "." + attr.Name.Local
				records, _ = appendAttributeSecretRefs(records, line, configKey, attr.Value, sourceFormat)
			}
			stack = append(stack, frame)

		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].text.Write(node)
			}

		case xml.EndElement:
			if len(stack) == 0 {
				return nil, false
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			var parent *xmlFrame
			if len(stack) > 0 {
				parent = stack[len(stack)-1]
			}
			records = handleEndXMLFrame(
				top, parent, baseName, sourceFormat,
				records, servlets, filters, &servletOrder, &filterOrder,
				servletMappings, filterMappings,
			)
		}
	}

	for _, key := range servletOrder {
		rec := servlets[key]
		if pats := servletMappings[rec.servletName]; len(pats) > 0 {
			rec.urlPatterns = append(rec.urlPatterns, pats...)
			delete(servletMappings, rec.servletName)
		}
		records = append(records, *rec)
	}
	for sName, pats := range servletMappings {
		records = append(records, variableRecord{
			line:            1,
			configKind:      ConfigKindServletDeclaration,
			sourceFormat:    sourceFormat,
			servletName:     sName,
			urlPatterns:     pats,
			declarationKind: DeclarationKindServlet,
		})
	}
	for _, key := range filterOrder {
		rec := filters[key]
		if pats := filterMappings[rec.servletName]; len(pats) > 0 {
			rec.urlPatterns = append(rec.urlPatterns, pats...)
			delete(filterMappings, rec.servletName)
		}
		records = append(records, *rec)
	}
	for fName, pats := range filterMappings {
		records = append(records, variableRecord{
			line:            1,
			configKind:      ConfigKindServletDeclaration,
			sourceFormat:    sourceFormat,
			servletName:     fName,
			urlPatterns:     pats,
			declarationKind: DeclarationKindFilter,
		})
	}

	return records, true
}

func shouldSkipValueAttrScan(localName, kvName string) bool {
	if strings.TrimSpace(kvName) == "" {
		return false
	}
	switch strings.ToLower(localName) {
	case "property", "environment", "parameter":
		return true
	default:
		return false
	}
}

func appendAttributeSecretRefs(records []variableRecord, line int, configKey, value, sourceFormat string) ([]variableRecord, bool) {
	refs, isSec := inspectValue(configKey, value, sourceFormat)
	for _, ref := range refs {
		records = append(records, variableRecord{
			line:         line,
			configKind:   ConfigKindSecretReference,
			sourceFormat: sourceFormat,
			provider:     ref.provider,
			keyName:      ref.keyName,
			refPath:      ref.refPath,
			configKey:    configKey,
		})
	}
	return records, isSec
}

func initFrameFromAttrs(f *xmlFrame, attrs map[string]string) {
	for k, v := range attrs {
		switch strings.ToLower(k) {
		case "name":
			f.resName = v
			f.kvName = v
			if strings.EqualFold(f.localName, "component") {
				f.sName = v
			}
		case "value":
			f.kvValue = v
		case "type":
			f.resType = v
		case "factory":
			f.factory = v
		case "driverclassname", "driver-class", "driver":
			f.driver = v
		case "url", "jdbcurl", "brokerurl", "connection-url":
			f.url = v
		case "username", "user":
			f.username = v
		case "jndi-name", "jndiname":
			f.jndiName = safeJNDIName(v)
		case "class", "classname":
			f.sClass = v
		case "view-id":
			f.viewID = v
		case "action":
			f.action = v
		}
	}
}

func handleEndXMLFrame(
	top, parent *xmlFrame,
	baseName, sourceFormat string,
	records []variableRecord,
	servlets, filters map[string]*variableRecord,
	servletOrder, filterOrder *[]string,
	servletMappings, filterMappings map[string][]string,
) []variableRecord {
	tag := strings.ToLower(top.localName)
	text := strings.TrimSpace(top.text.String())

	if parent != nil {
		records = applyXMLChildTextToParent(top, parent, tag, text, sourceFormat, records)
	} else if tag == "property" && strings.TrimSpace(top.kvName) != "" {
		v := textutil.FirstNonEmpty(top.kvValue, text)
		records, _ = appendAttributeSecretRefs(records, top.startLine, top.kvName, v, sourceFormat)
	}

	records = emitXMLElementRecords(
		top, tag, baseName, sourceFormat,
		records, servlets, filters, servletOrder, filterOrder,
		servletMappings, filterMappings,
	)

	if top.hasPass && tag != "resource" && tag != "resourcelink" && tag != "datasource" &&
		tag != "local-tx-datasource" && tag != "xa-datasource" {
		configKey := tag + ".password"
		records, _ = appendAttributeSecretRefs(records, top.passLine, configKey, top.passVal, sourceFormat)
	}
	return records
}

func applyXMLChildTextToParent(
	top, parent *xmlFrame,
	tag, text, sourceFormat string,
	records []variableRecord,
) []variableRecord {
	parentTag := strings.ToLower(parent.localName)
	switch tag {
	case "servlet-name", "filter-name":
		parent.sName = text
	case "servlet-class", "jsp-file":
		if parentTag == "servlet" {
			parent.sClass = text
		}
	case "filter-class":
		if parentTag == "filter" {
			parent.sClass = text
		}
	case "listener-class":
		if parentTag == "listener" {
			parent.sClass = text
		}
	case "url-pattern":
		if text != "" {
			parent.patterns = append(parent.patterns, text)
		}
	case "res-ref-name", "resource-env-ref-name", "jndi-name":
		if clean := safeJNDIName(text); clean != "" {
			parent.jndiName = clean
		}
	case "res-type", "resource-env-ref-type":
		parent.resType = text
	case "connection-url":
		parent.url = text
	case "driver-class":
		parent.driver = text
	case "user-name":
		parent.username = text
	case "password", "passwd", "pwd":
		parent.hasPass = true
		parent.passVal = text
		parent.passLine = top.startLine
	case "param-name", "env-entry-name":
		parent.kvName = text
	case "param-value", "env-entry-value":
		parent.kvValue = text
		parent.kvLine = top.startLine
	case "property":
		if strings.TrimSpace(top.kvName) != "" {
			v := textutil.FirstNonEmpty(top.kvValue, text)
			var isSec bool
			records, isSec = appendAttributeSecretRefs(records, top.startLine, top.kvName, v, sourceFormat)
			if isJNDINamePropertyKey(top.kvName) && !isSecretKeyName(top.kvName) && !isSec && parent.jndiName == "" {
				if clean := safeJNDIName(v); clean != "" {
					parent.jndiName = clean
				}
			}
		}
	}
	return records
}

func emitXMLElementRecords(
	top *xmlFrame,
	tag, baseName, sourceFormat string,
	records []variableRecord,
	servlets, filters map[string]*variableRecord,
	servletOrder, filterOrder *[]string,
	servletMappings, filterMappings map[string][]string,
) []variableRecord {
	switch tag {
	case "init-param", "context-param", "env-entry":
		if top.kvName != "" && top.kvValue != "" {
			ln := top.kvLine
			if ln < 1 {
				ln = top.startLine
			}
			records, _ = appendAttributeSecretRefs(records, ln, top.kvName, top.kvValue, sourceFormat)
		}
	case "environment", "parameter":
		if strings.TrimSpace(top.kvName) != "" && top.kvValue != "" {
			records, _ = appendAttributeSecretRefs(records, top.startLine, top.kvName, top.kvValue, sourceFormat)
		}
	case "servlet":
		upsertXMLHandlerDeclaration(servlets, servletOrder, top, DeclarationKindServlet, sourceFormat)
	case "servlet-mapping":
		if top.sName != "" && len(top.patterns) > 0 {
			servletMappings[top.sName] = append(servletMappings[top.sName], top.patterns...)
		}
	case "filter":
		upsertXMLHandlerDeclaration(filters, filterOrder, top, DeclarationKindFilter, sourceFormat)
	case "filter-mapping":
		if top.sName != "" && len(top.patterns) > 0 {
			filterMappings[top.sName] = append(filterMappings[top.sName], top.patterns...)
		}
	case "listener":
		if top.sClass != "" {
			records = append(records, variableRecord{
				line:            top.startLine,
				configKind:      ConfigKindServletDeclaration,
				sourceFormat:    sourceFormat,
				servletName:     shortClassName(top.sClass),
				className:       top.sClass,
				declarationKind: DeclarationKindListener,
			})
		}
	case "resource-ref", "resource-env-ref":
		if top.jndiName != "" || top.resType != "" {
			records = append(records, variableRecord{
				line:         top.startLine,
				configKind:   ConfigKindJNDIResource,
				sourceFormat: sourceFormat,
				jndiName:     top.jndiName,
				resourceType: top.resType,
			})
		}
	case "resource", "resourcelink", "datasource", "local-tx-datasource", "xa-datasource":
		records = appendXMLResourceOrDatasource(records, top, sourceFormat)
	case "component":
		records = appendXMLComponentRecords(records, top, baseName, sourceFormat)
	case "page":
		if top.viewID != "" || top.action != "" {
			records = append(records, variableRecord{
				line:            top.startLine,
				configKind:      ConfigKindServletDeclaration,
				sourceFormat:    sourceFormat,
				servletName:     textutil.FirstNonEmpty(top.viewID, top.action),
				className:       top.action,
				urlPattern:      top.viewID,
				framework:       "seam",
				declarationKind: DeclarationKindFramework,
			})
		}
	}
	return records
}

func upsertXMLHandlerDeclaration(
	target map[string]*variableRecord,
	order *[]string,
	top *xmlFrame,
	declKind, sourceFormat string,
) {
	if top.sName == "" && top.sClass == "" {
		return
	}
	key := textutil.FirstNonEmpty(top.sName, top.sClass)
	if _, exists := target[key]; !exists {
		*order = append(*order, key)
	}
	target[key] = &variableRecord{
		line:            top.startLine,
		configKind:      ConfigKindServletDeclaration,
		sourceFormat:    sourceFormat,
		servletName:     top.sName,
		className:       top.sClass,
		declarationKind: declKind,
	}
}

func appendXMLComponentRecords(records []variableRecord, top *xmlFrame, baseName, sourceFormat string) []variableRecord {
	if top.sName != "" || top.sClass != "" {
		records = append(records, variableRecord{
			line:            top.startLine,
			configKind:      ConfigKindServletDeclaration,
			sourceFormat:    sourceFormat,
			servletName:     top.sName,
			className:       top.sClass,
			framework:       frameworkFromXMLName(baseName),
			declarationKind: DeclarationKindFramework,
		})
	}
	if top.jndiName != "" {
		records = append(records, variableRecord{
			line:         top.startLine,
			configKind:   ConfigKindJNDIResource,
			sourceFormat: sourceFormat,
			jndiName:     top.jndiName,
			resourceType: top.sClass,
		})
	}
	return records
}
