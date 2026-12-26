// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"path"
	"strings"
)

func initResolveIndexes(rctx *resolveContext) {
	rctx.filesNoExt = make(map[string]string, len(rctx.indexedFiles))
	rctx.modBySuffix = make(map[string][]string, len(rctx.indexedModules)*2)
	rctx.fileModBySuffix = make(map[string][]string, len(rctx.indexedFiles)*2)
	rctx.goImportCache = make(map[string]string, 256)
	rctx.lexImportCache = make(map[string]string, 256)

	for mod := range rctx.indexedModules {
		if mod == "." || mod == "" {
			continue
		}
		for _, suf := range pathSuffixes(mod) {
			rctx.modBySuffix[suf] = appendUniqueCapped(rctx.modBySuffix[suf], mod, 2)
		}
	}
	for relPath, mod := range rctx.indexedFiles {
		noExt := strings.TrimSuffix(relPath, path.Ext(relPath))
		rctx.filesNoExt[noExt] = mod
		for _, suf := range pathSuffixes(noExt) {
			rctx.fileModBySuffix[suf] = appendUniqueCapped(rctx.fileModBySuffix[suf], mod, 2)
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

func appendUniqueCapped(slice []string, value string, capLimit int) []string {
	for _, existing := range slice {
		if existing == value {
			return slice
		}
	}
	if len(slice) >= capLimit {
		return slice
	}
	return append(slice, value)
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

func candidateMatchesImport(
	meta fileResolveMeta,
	c candidateNode,
	impPath string,
	rctx resolveContext,
) bool {
	if meta.Extractor == ExtractorGoAST {
		return goImportMatchesModule(impPath, c.ModulePath)
	}

	if strings.HasPrefix(impPath, ".") {
		resolved := path.Clean(path.Join(meta.ModulePath, impPath))
		noExt := strings.TrimSuffix(c.Path, path.Ext(c.Path))
		if noExt == resolved || noExt == resolved+"/index" || c.ModulePath == resolved {
			return true
		}
	}

	normImp := normalizeLexicalImportPath(impPath)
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
			if _, ok := rctx.indexedModules[suf]; ok {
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

	if strings.HasPrefix(impPath, ".") {
		resolved := path.Clean(path.Join(meta.ModulePath, impPath))
		if _, ok := rctx.indexedModules[resolved]; ok {
			return resolved, true
		}
		if mod, ok := rctx.filesNoExt[resolved]; ok {
			return mod, true
		}
		if mod, ok := rctx.filesNoExt[resolved+"/index"]; ok {
			return mod, true
		}
		return "", false
	}

	normImp := normalizeLexicalImportPath(impPath)
	if normImp == "" {
		return "", false
	}
	if cached, ok := rctx.lexImportCache[normImp]; ok {
		return cached, cached != ""
	}
	if matched, ok := matchLexicalModule(normImp, rctx); ok {
		if rctx.lexImportCache != nil {
			rctx.lexImportCache[normImp] = matched
		}
		return matched, true
	}
	if rctx.lexImportCache != nil {
		rctx.lexImportCache[normImp] = ""
	}
	return "", false
}

func matchLexicalModule(normImp string, rctx resolveContext) (string, bool) {
	if mods := rctx.modBySuffix[normImp]; len(mods) == 1 {
		return mods[0], true
	} else if len(mods) > 1 {
		return "", false
	}
	for _, suf := range pathSuffixes(normImp) {
		if suf == "." || suf == "" {
			continue
		}
		if _, ok := rctx.indexedModules[suf]; ok {
			return suf, true
		}
	}
	if mods := rctx.fileModBySuffix[normImp]; len(mods) == 1 {
		return mods[0], true
	}
	return "", false
}

func goImportMatchesModule(impPath, modPath string) bool {
	if modPath == "" || modPath == "." {
		return false
	}
	return impPath == modPath || strings.HasSuffix(impPath, "/"+modPath)
}

func normalizeLexicalImportPath(impPath string) string {
	s := strings.TrimSpace(impPath)
	s = strings.TrimSuffix(s, ";")
	s = strings.TrimPrefix(s, "crate::")
	s = strings.TrimPrefix(s, "self::")
	s = strings.TrimPrefix(s, "super::")
	s = strings.NewReplacer("::", "/", "\\", "/").Replace(s)
	if !strings.Contains(s, "/") {
		s = strings.ReplaceAll(s, ".", "/")
	}
	return strings.Trim(s, "/")
}
