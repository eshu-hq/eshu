// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"path"
	"strings"
)

func initResolveIndexes(rctx *resolveContext) {
	rctx.filesNoExt = make(map[string][]indexedFileEntry, len(rctx.indexedFiles))
	rctx.modBySuffix = make(map[string][]string, len(rctx.indexedModules)*2)
	rctx.fileModBySuffix = make(map[string][]indexedFileEntry, len(rctx.indexedFiles)*2)
	rctx.goImportCache = make(map[string]string, 256)
	rctx.lexImportCache = make(map[lexImportCacheKey]string, 256)

	for mod := range rctx.indexedModules {
		if mod == "." || mod == "" {
			continue
		}
		for _, suf := range pathSuffixes(mod) {
			rctx.modBySuffix[suf] = appendUniqueString(rctx.modBySuffix[suf], mod)
		}
	}
	for relPath, entry := range rctx.indexedFiles {
		noExt := strings.TrimSuffix(relPath, path.Ext(relPath))
		rctx.filesNoExt[noExt] = append(rctx.filesNoExt[noExt], entry)
		for _, suf := range pathSuffixes(noExt) {
			rctx.fileModBySuffix[suf] = append(rctx.fileModBySuffix[suf], entry)
		}
	}
}

func pathSuffixes(p string) []string {
	if p == "" {
		return nil
	}
	out := []string{p}
	for i := 0; i < len(p); i++ {
		if p[i] == '/' && i+1 < len(p) {
			out = append(out, p[i+1:])
		}
	}
	return out
}

func moduleHasCompatibleLanguage(rctx resolveContext, mod, srcLang string) bool {
	langs, ok := rctx.indexedModules[mod]
	if !ok {
		return false
	}
	for dstLang := range langs {
		if languagesCompatible(srcLang, dstLang) {
			return true
		}
	}
	return false
}

func uniqueCompatibleModuleFromEntries(entries []indexedFileEntry, srcLang string) (string, bool) {
	var matched string
	for _, e := range entries {
		if !languagesCompatible(srcLang, e.Language) {
			continue
		}
		if matched == "" {
			matched = e.ModulePath
		} else if matched != e.ModulePath {
			return "", false
		}
	}
	return matched, matched != ""
}

func uniqueCompatibleModuleFromList(rctx resolveContext, mods []string, srcLang string) (matched string, count int) {
	for _, mod := range mods {
		if !moduleHasCompatibleLanguage(rctx, mod, srcLang) {
			continue
		}
		if matched == "" {
			matched = mod
			count = 1
		} else if matched != mod {
			count++
			return "", count
		}
	}
	return matched, count
}

func isRustRelativeImport(impPath string) bool {
	s := strings.TrimSuffix(strings.TrimSpace(impPath), ";")
	return s == "super" || s == "self" || strings.HasPrefix(s, "super::") || strings.HasPrefix(s, "self::")
}

func resolveRustRelativeImport(meta fileResolveMeta, impPath string, rctx resolveContext) (string, bool) {
	s := strings.TrimSuffix(strings.TrimSpace(impPath), ";")
	rawParts := strings.Split(s, "::")
	baseDir := meta.ModulePath
	if baseDir == "" {
		baseDir = "."
	}
	i := 0
	for i < len(rawParts) {
		seg := strings.TrimSpace(rawParts[i])
		if seg == "self" {
			i++
			continue
		}
		if seg == "super" {
			if baseDir == "" || baseDir == "." {
				return "", false
			}
			baseDir = path.Dir(baseDir)
			i++
			continue
		}
		break
	}

	var rem []string
	for ; i < len(rawParts); i++ {
		seg := strings.TrimSpace(rawParts[i])
		if seg == "" || seg == "*" || strings.HasPrefix(seg, "{") {
			break
		}
		rem = append(rem, seg)
	}

	for k := len(rem); k >= 1; k-- {
		candidate := path.Clean(path.Join(append([]string{baseDir}, rem[:k]...)...))
		if moduleHasCompatibleLanguage(rctx, candidate, meta.Language) {
			return candidate, true
		}
		if mod, ok := uniqueCompatibleModuleFromEntries(rctx.filesNoExt[candidate], meta.Language); ok {
			return mod, true
		}
	}

	if moduleHasCompatibleLanguage(rctx, baseDir, meta.Language) {
		return baseDir, true
	}
	return "", false
}

func candidateMatchesAnyImport(
	meta fileResolveMeta,
	c candidateNode,
	impPaths []string,
	rctx resolveContext,
) bool {
	for _, impPath := range impPaths {
		if candidateMatchesImport(meta, c, impPath, rctx) {
			return true
		}
	}
	return false
}

func isJSTSLanguage(lang string) bool {
	return lang == "javascript" || lang == "typescript"
}

func esmExtensionCompatible(impExt, candExt string) bool {
	impExt = strings.ToLower(impExt)
	candExt = strings.ToLower(candExt)
	switch impExt {
	case ".js":
		return candExt == ".js" || candExt == ".ts" || candExt == ".tsx" || candExt == ".jsx"
	case ".jsx":
		return candExt == ".jsx" || candExt == ".tsx"
	case ".mjs":
		return candExt == ".mjs" || candExt == ".mts" || candExt == ".ts"
	case ".cjs":
		return candExt == ".cjs" || candExt == ".cts" || candExt == ".ts"
	case ".ts":
		return candExt == ".ts"
	case ".tsx":
		return candExt == ".tsx"
	case ".mts":
		return candExt == ".mts" || candExt == ".ts"
	case ".cts":
		return candExt == ".cts" || candExt == ".ts"
	default:
		return false
	}
}

func matchRelativeJSTSModule(meta fileResolveMeta, impPath string, rctx resolveContext) (string, bool) {
	resolved := path.Clean(path.Join(meta.ModulePath, impPath))
	if stem, impExt, hasExt := stripJSTSSourceExt(resolved); hasExt {
		if entry, ok := rctx.indexedFiles[resolved]; ok && languagesCompatible(meta.Language, entry.Language) {
			return entry.ModulePath, true
		}
		var matched []indexedFileEntry
		for _, entry := range rctx.filesNoExt[stem] {
			if !languagesCompatible(meta.Language, entry.Language) {
				continue
			}
			if esmExtensionCompatible(impExt, path.Ext(entry.Path)) {
				matched = append(matched, entry)
			}
		}
		return uniqueCompatibleModuleFromEntries(matched, meta.Language)
	}
	if moduleHasCompatibleLanguage(rctx, resolved, meta.Language) {
		return resolved, true
	}
	if mod, ok := uniqueCompatibleModuleFromEntries(rctx.filesNoExt[resolved], meta.Language); ok {
		return mod, true
	}
	if mod, ok := uniqueCompatibleModuleFromEntries(rctx.filesNoExt[resolved+"/index"], meta.Language); ok {
		return mod, true
	}
	return "", false
}

func candidateMatchesRelativeJSTSImport(
	meta fileResolveMeta,
	c candidateNode,
	impPath string,
	rctx resolveContext,
) bool {
	resolved := path.Clean(path.Join(meta.ModulePath, impPath))
	if stem, impExt, hasExt := stripJSTSSourceExt(resolved); hasExt {
		if entry, ok := rctx.indexedFiles[resolved]; ok && languagesCompatible(meta.Language, entry.Language) {
			return c.Path == entry.Path
		}
		if c.Path == resolved {
			return true
		}
		candStem, candExt, candHasExt := stripJSTSSourceExt(c.Path)
		return candHasExt && candStem == stem && esmExtensionCompatible(impExt, candExt)
	}
	noExt := strings.TrimSuffix(c.Path, path.Ext(c.Path))
	return noExt == resolved || noExt == resolved+"/index" || c.ModulePath == resolved
}

func candidateMatchesImport(
	meta fileResolveMeta,
	c candidateNode,
	impPath string,
	rctx resolveContext,
) bool {
	if !languagesCompatible(meta.Language, c.Language) {
		return false
	}
	if meta.Extractor == ExtractorGoAST {
		return goImportMatchesModule(impPath, c.ModulePath)
	}
	if meta.Language == "rust" && isRustRelativeImport(impPath) {
		targetMod, ok := resolveRustRelativeImport(meta, impPath, rctx)
		return ok && c.ModulePath == targetMod
	}
	if isJSTSLanguage(meta.Language) && strings.HasPrefix(impPath, ".") {
		return candidateMatchesRelativeJSTSImport(meta, c, impPath, rctx)
	}

	if strings.HasPrefix(impPath, ".") {
		resolved := path.Clean(path.Join(meta.ModulePath, impPath))
		noExt := strings.TrimSuffix(c.Path, path.Ext(c.Path))
		if noExt == resolved || noExt == resolved+"/index" || c.ModulePath == resolved {
			return true
		}
	}

	normImp := normalizeLexicalImportPath(meta.Language, impPath)
	noExt := strings.TrimSuffix(c.Path, path.Ext(c.Path))
	if noExt == normImp || strings.HasSuffix(noExt, "/"+normImp) {
		return true
	}
	if c.ModulePath == normImp || strings.HasSuffix(c.ModulePath, "/"+normImp) {
		return true
	}
	if targetMod, ok := matchImportToModule(meta, impPath, rctx); ok && c.ModulePath == targetMod {
		return true
	}
	return false
}

func matchImportToModule(meta fileResolveMeta, impPath string, rctx resolveContext) (string, bool) {
	if meta.Extractor == ExtractorGoAST {
		if cached, ok := rctx.goImportCache[impPath]; ok {
			return cached, cached != ""
		}
		for _, suf := range pathSuffixes(impPath) {
			if suf == "." || suf == "" {
				continue
			}
			if moduleHasCompatibleLanguage(rctx, suf, "go") {
				if rctx.goImportCache != nil {
					rctx.goImportCache[impPath] = suf
				}
				return suf, true
			}
		}
		if rctx.goImportCache != nil {
			rctx.goImportCache[impPath] = ""
		}
		return "", false
	}

	if meta.Language == "rust" && isRustRelativeImport(impPath) {
		return resolveRustRelativeImport(meta, impPath, rctx)
	}
	if isJSTSLanguage(meta.Language) && strings.HasPrefix(impPath, ".") {
		return matchRelativeJSTSModule(meta, impPath, rctx)
	}

	if strings.HasPrefix(impPath, ".") {
		resolved := path.Clean(path.Join(meta.ModulePath, impPath))
		if moduleHasCompatibleLanguage(rctx, resolved, meta.Language) {
			return resolved, true
		}
		if mod, ok := uniqueCompatibleModuleFromEntries(rctx.filesNoExt[resolved], meta.Language); ok {
			return mod, true
		}
		if mod, ok := uniqueCompatibleModuleFromEntries(rctx.filesNoExt[resolved+"/index"], meta.Language); ok {
			return mod, true
		}
		return "", false
	}

	normImp := normalizeLexicalImportPath(meta.Language, impPath)
	if normImp == "" {
		return "", false
	}
	cacheKey := lexImportCacheKey{Language: meta.Language, NormImp: normImp}
	if cached, ok := rctx.lexImportCache[cacheKey]; ok {
		return cached, cached != ""
	}
	if matched, ok := matchLexicalModule(meta.Language, normImp, rctx); ok {
		if rctx.lexImportCache != nil {
			rctx.lexImportCache[cacheKey] = matched
		}
		return matched, true
	}
	if rctx.lexImportCache != nil {
		rctx.lexImportCache[cacheKey] = ""
	}
	return "", false
}

func matchLexicalModule(srcLang, normImp string, rctx resolveContext) (string, bool) {
	if mod, count := uniqueCompatibleModuleFromList(rctx, rctx.modBySuffix[normImp], srcLang); count == 1 {
		return mod, true
	} else if count > 1 {
		return "", false
	}
	for _, suf := range pathSuffixes(normImp) {
		if suf == "." || suf == "" {
			continue
		}
		if moduleHasCompatibleLanguage(rctx, suf, srcLang) {
			return suf, true
		}
	}
	if mod, ok := uniqueCompatibleModuleFromEntries(rctx.fileModBySuffix[normImp], srcLang); ok {
		return mod, true
	}
	return "", false
}

func goImportMatchesModule(impPath, modPath string) bool {
	if modPath == "" || modPath == "." {
		return false
	}
	return impPath == modPath || strings.HasSuffix(impPath, "/"+modPath)
}

func normalizeLexicalImportPath(lang, impPath string) string {
	s := strings.TrimSpace(impPath)
	s = strings.TrimSuffix(s, ";")
	s = strings.TrimPrefix(s, "crate::")
	s = strings.TrimPrefix(s, "self::")
	s = strings.TrimPrefix(s, "super::")
	s = strings.NewReplacer("::", "/", "\\", "/").Replace(s)
	if isJSTSLanguage(lang) && strings.Contains(s, "/") {
		s, _, _ = stripJSTSSourceExt(s)
	}
	if !strings.Contains(s, "/") {
		s = strings.ReplaceAll(s, ".", "/")
	}
	return strings.Trim(s, "/")
}
