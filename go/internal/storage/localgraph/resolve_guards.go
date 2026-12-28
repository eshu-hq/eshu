// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import "strings"

func languagesCompatible(srcLang, dstLang string) bool {
	if srcLang == "" || dstLang == "" {
		return false
	}
	if srcLang == dstLang {
		return true
	}
	switch srcLang {
	case "javascript":
		return dstLang == "typescript"
	case "typescript":
		return dstLang == "javascript"
	case "java":
		return dstLang == "kotlin"
	case "kotlin":
		return dstLang == "java"
	case "c":
		return dstLang == "cpp"
	case "cpp":
		return dstLang == "c"
	default:
		return false
	}
}

func filterCandidatesByLanguage(cands []candidateNode, srcLang string) []candidateNode {
	if len(cands) == 0 {
		return nil
	}
	out := make([]candidateNode, 0, len(cands))
	for _, c := range cands {
		if languagesCompatible(srcLang, c.Language) {
			out = append(out, c)
		}
	}
	return out
}

func filterOutMethods(cands []candidateNode) []candidateNode {
	out := make([]candidateNode, 0, len(cands))
	for _, c := range cands {
		if c.Kind != "method" {
			out = append(out, c)
		}
	}
	return out
}

func isExplicitReceiverLanguage(lang string) bool {
	switch lang {
	case "go", "php", "python", "javascript", "typescript", "rust":
		return true
	default:
		return false
	}
}

func isImplicitThisLanguage(lang string) bool {
	switch lang {
	case "java", "kotlin", "csharp", "cpp", "c", "swift", "ruby":
		return true
	default:
		return false
	}
}

func isStdlibQualifier(lang, qualifier string) bool {
	switch lang {
	case "cpp", "c":
		return qualifier == "std"
	case "java", "kotlin":
		switch qualifier {
		case "Assert", "Map", "List", "Set", "Math", "System",
			"Collections", "Arrays", "Objects", "Optional", "Stream",
			"String", "Integer", "Long", "Double", "Boolean",
			"Files", "Paths", "Collectors":
			return true
		}
	case "python":
		switch qualifier {
		case "dict", "list", "set", "str", "tuple",
			"int", "float", "bool", "bytes", "object", "builtins",
			"os", "sys", "re", "json", "math", "time", "logging",
			"typing", "functools", "itertools", "collections",
			"datetime", "pathlib", "subprocess", "urllib", "http",
			"asyncio", "unittest", "pytest", "io", "shutil",
			"tempfile", "hashlib", "uuid", "dataclasses", "enum":
			return true
		}
	case "javascript", "typescript":
		switch qualifier {
		case "Object", "Array", "Math", "JSON", "Promise",
			"Number", "String", "Date", "Reflect", "console",
			"Map", "Set", "Symbol", "Error", "RegExp":
			return true
		}
	case "csharp":
		switch qualifier {
		case "Console", "Math", "Enumerable", "String", "Task",
			"File", "Path", "Directory", "Convert", "Guid", "DateTime", "Assert":
			return true
		}
	case "php":
		switch qualifier {
		case "PDO", "DateTime", "DateTimeImmutable", "Closure",
			"Exception", "RuntimeException", "InvalidArgumentException":
			return true
		}
	case "rust":
		switch qualifier {
		case "std", "core", "alloc", "Vec", "Option", "Result",
			"String", "HashMap", "HashSet", "BTreeMap", "BTreeSet",
			"Box", "Arc", "Rc":
			return true
		}
	}
	return false
}

func isPythonPropertyGetter(c candidateNode) bool {
	if c.Language != "python" || c.Signature == "" {
		return false
	}
	idx := strings.Index(c.Signature, "def ")
	if idx <= 0 {
		return false
	}
	for _, tok := range strings.Fields(c.Signature[:idx]) {
		if !strings.HasPrefix(tok, "@") {
			continue
		}
		dec := strings.TrimPrefix(tok, "@")
		if paren := strings.IndexByte(dec, '('); paren >= 0 {
			dec = dec[:paren]
		}
		switch dec {
		case "property", "builtins.property", "cached_property", "functools.cached_property":
			return true
		}
	}
	return false
}

func filterCandidatesForEdgeKind(cands []candidateNode, edgeKind string) []candidateNode {
	if len(cands) == 0 {
		return nil
	}
	switch edgeKind {
	case EdgeKindCalls:
		out := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind != "function" && c.Kind != "method" && c.Kind != "class" {
				continue
			}
			if isPythonPropertyGetter(c) {
				continue
			}
			out = append(out, c)
		}
		return out
	case EdgeKindInherits:
		out := make([]candidateNode, 0, len(cands))
		for _, c := range cands {
			if c.Kind == "struct" || c.Kind == "interface" || c.Kind == "class" || c.Kind == "type" {
				out = append(out, c)
			}
		}
		return out
	default:
		return cands
	}
}
