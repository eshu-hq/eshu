// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package git

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/collector/repo/discovery"
)

const (
	generatedJavaScriptBundleMinBytes = 256 * 1024
	vendoredBrowserLibraryPrefixBytes = 16 * 1024
)

func filterGeneratedNativeSnapshotFiles(files []discovery.FileWithSize, stats *discovery.DiscoveryStats) []discovery.FileWithSize {
	kept, _ := filterGeneratedNativeSnapshotFilesWithSkippedPaths("", files, stats)
	return kept
}

func filterGeneratedNativeSnapshotFilesWithSkippedPaths(
	repoRoot string,
	files []discovery.FileWithSize,
	stats *discovery.DiscoveryStats,
) ([]discovery.FileWithSize, []string) {
	filtered := files[:0]
	var skippedRelPaths []string
	for _, file := range files {
		if reason, ok := generatedNativeSnapshotSkipReason(file.Path); ok {
			if stats.FilesSkippedByContent == nil {
				stats.FilesSkippedByContent = make(map[string]int)
			}
			stats.FilesSkippedByContent[reason]++
			if repoRoot != "" {
				if rel, relErr := filepath.Rel(repoRoot, file.Path); relErr == nil {
					skippedRelPaths = append(skippedRelPaths, filepath.ToSlash(filepath.Clean(rel)))
				}
			}
			continue
		}
		filtered = append(filtered, file)
	}
	return filtered, skippedRelPaths
}

func generatedNativeSnapshotSkipReason(path string) (string, bool) {
	if isVendoredZendFrameworkFile(path) {
		return "vendored-zend-framework", true
	}
	if isVendoredPluploadFile(path) {
		return "vendored-plupload", true
	}
	if isVendoredAurigmaFile(path) {
		return "vendored-aurigma", true
	}
	if isVendoredPHPCASFile(path) {
		return "vendored-phpcas", true
	}
	if isVendoredMinifyFile(path) {
		return "vendored-minify", true
	}
	if isVendoredFusionChartsFile(path) {
		return "vendored-fusioncharts", true
	}
	if isVendoredMapControlFile(path) {
		return "vendored-mapcontrol", true
	}
	if isVendoredBrowserLibraryFile(path) {
		return "vendored-browser-library", true
	}
	if isVendoredFPDFFile(path) {
		return "vendored-fpdf", true
	}
	if isVendoredPEARFile(path) {
		return "vendored-pear", true
	}
	prefix, ok := largeJavaScriptBundlePrefix(path)
	if !ok {
		return "", false
	}
	switch {
	case isWebpackBootstrapPrefix(prefix):
		return "generated-webpack", true
	case isRollupBootstrapPrefix(prefix):
		return "generated-rollup", true
	case isESBuildBootstrapPrefix(prefix):
		return "generated-esbuild", true
	case isParcelBootstrapPrefix(prefix):
		return "generated-parcel", true
	}
	return "", false
}

func largeJavaScriptBundlePrefix(path string) (string, bool) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext != ".js" && ext != ".cjs" && ext != ".mjs" {
		return "", false
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() < generatedJavaScriptBundleMinBytes {
		return "", false
	}
	file, err := os.Open(path) // #nosec G304 -- reads indexed repo file at a path derived from the scan target, not user-supplied input
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, 8192)
	n, err := file.Read(buf)
	if err != nil && n == 0 {
		return "", false
	}
	return string(buf[:n]), true
}

// isWebpackBootstrapPrefix reports whether a file's first bytes are a webpack
// bundle header.
//
// Two tokens are required of every match: the `webpackBootstrap` label webpack
// writes into its bootstrap IIFE, and the `/******/` banner it prefixes every
// runtime line with. Neither is something a person types. On top of those, one
// module-table token settles it — `installedModules` for webpack 4,
// `__webpack_modules__` for webpack 5.
//
// The webpack 5 arm used to also demand `__webpack_module_cache__` and
// `function __webpack_require__`. Webpack emits those only when the chunk needs
// them (`if (useRequire || moduleCache)` and `if (useRequire)` in
// JavascriptModulesPlugin), so a build that extracts its runtime into a
// separate chunk produces neither in any other chunk. That is
// `optimization.runtimeChunk`, an ordinary configuration, and requiring the two
// sent every such bundle to a full tree-sitter parse (#4782).
//
// What that costs depends on size, and the interesting range is narrower than
// it looks. Above 1 MiB #4766's jsParseByteCap already keeps the file away from
// tree-sitter, so the seconds-scale figures quoted in #4782 are that fix's
// evidence, not this one's. Between this sniffer's 256 KiB floor and that cap a
// bundle is fully parsed: measured at 1.9s for a 0.58MB split-runtime chunk
// (2.5s with dataflow) against 0.2ms to sniff it, and 17k phantom function and
// call entities that no longer reach the graph.
func isWebpackBootstrapPrefix(prefix string) bool {
	return strings.Contains(prefix, "webpackBootstrap") &&
		strings.Contains(prefix, "/******/") &&
		(strings.Contains(prefix, "installedModules") ||
			strings.Contains(prefix, "__webpack_modules__"))
}

func isRollupBootstrapPrefix(prefix string) bool {
	return strings.Contains(prefix, "var commonjsGlobal = typeof globalThis") &&
		strings.Contains(prefix, "function getDefaultExportFromCjs") &&
		strings.Contains(prefix, "function getAugmentedNamespace") &&
		strings.Contains(prefix, "Object.defineProperty(a, '__esModule'")
}

func isESBuildBootstrapPrefix(prefix string) bool {
	return strings.Contains(prefix, "var __defProp = Object.defineProperty") &&
		strings.Contains(prefix, "var __getOwnPropNames = Object.getOwnPropertyNames") &&
		strings.Contains(prefix, "var __commonJS =") &&
		strings.Contains(prefix, "var __copyProps =") &&
		(strings.Contains(prefix, "var __toESM =") || strings.Contains(prefix, "var __toCommonJS ="))
}

func isParcelBootstrapPrefix(prefix string) bool {
	return strings.Contains(prefix, "$parcel$global") &&
		strings.Contains(prefix, "parcelRequire") &&
		strings.Contains(prefix, "newRequire.isParcelRequire = true") &&
		strings.Contains(prefix, "newRequire.Module = Module")
}

func isVendoredZendFrameworkFile(path string) bool {
	normalized := filepath.ToSlash(path)
	if !strings.Contains(normalized, "/library/Zend/") && !strings.Contains(normalized, "/Zend/") {
		return false
	}
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".php"
}

func isVendoredPluploadFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
		return false
	}
	normalizedPath := strings.ToLower(filepath.ToSlash(path))
	name := strings.ToLower(filepath.Base(path))
	if !strings.Contains(normalizedPath, "/plupload/js/") || !strings.HasPrefix(name, "plupload.") {
		return false
	}
	prefix, ok := javascriptFilePrefix(path, vendoredBrowserLibraryPrefixBytes)
	if !ok {
		return false
	}
	normalizedPrefix := strings.ToLower(prefix)
	return strings.Contains(normalizedPrefix, "window.plupload") &&
		strings.Contains(normalizedPrefix, "version")
}

func isVendoredAurigmaFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
		return false
	}
	normalizedPath := strings.ToLower(filepath.ToSlash(path))
	if !strings.Contains(normalizedPath, "/aurigma/") {
		return false
	}
	name := strings.ToLower(filepath.Base(path))
	prefix, ok := javascriptFilePrefix(path, vendoredBrowserLibraryPrefixBytes)
	if !ok {
		return false
	}
	normalizedPrefix := strings.ToLower(prefix)
	switch {
	case strings.HasPrefix(name, "aurigma.htmluploader."):
		return strings.Contains(normalizedPrefix, "htmluploadercontrol")
	case strings.HasPrefix(name, "aurigma.imageuploader"):
		return strings.Contains(normalizedPrefix, "imageuploaderflash")
	default:
		return false
	}
}

func isVendoredPHPCASFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".php" {
		return false
	}
	normalized := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(normalized, "/library/cas/cas/")
}

func isVendoredMinifyFile(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(normalized, "/library/minify/min/")
}

func isVendoredFusionChartsFile(path string) bool {
	normalized := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(normalized, "/library/fusioncharts/") ||
		strings.Contains(normalized, "/library/powercharts/")
}

func isVendoredMapControlFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
		return false
	}
	if strings.ToLower(filepath.Base(path)) != "mapcontrol.js" {
		return false
	}
	prefix, ok := javascriptFilePrefix(path, vendoredBrowserLibraryPrefixBytes)
	if !ok {
		return false
	}
	normalized := strings.ToLower(prefix)
	return strings.Contains(normalized, "bing maps") &&
		strings.Contains(normalized, "virtual earth") &&
		strings.Contains(normalized, "mapcontrol.features")
}

func isVendoredBrowserLibraryFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".js" && ext != ".mjs" && ext != ".cjs" {
		return false
	}
	name := strings.ToLower(filepath.Base(path))
	switch {
	case name == "jquery.js" || name == "jquery-ui.js":
		return true
	case strings.HasPrefix(name, "jquery.") || strings.HasPrefix(name, "jquery-"):
		return hasVendoredBrowserLibrarySignature(path)
	case strings.HasPrefix(name, "galleria") && strings.HasSuffix(name, ".js"):
		return true
	case strings.HasPrefix(name, "shadowbox") && strings.HasSuffix(name, ".js"):
		return true
	case strings.HasPrefix(name, "sizzle") && strings.HasSuffix(name, ".js"):
		return true
	case strings.HasPrefix(name, "swfobject") && strings.HasSuffix(name, ".js"):
		return true
	case strings.Contains("/"+filepath.ToSlash(path)+"/", "/jwplayer/"):
		return true
	default:
		return hasVendoredBrowserLibrarySignature(path)
	}
}

func hasVendoredBrowserLibrarySignature(path string) bool {
	prefix, ok := javascriptFilePrefix(path, vendoredBrowserLibraryPrefixBytes)
	if !ok {
		return false
	}
	normalized := strings.ToLower(prefix)
	name := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(normalized, "jquery foundation") &&
		strings.Contains(normalized, "jquery.org/license"):
		return true
	case strings.Contains(normalized, "bootstrap v") &&
		strings.Contains(normalized, "getbootstrap.com"):
		return true
	case strings.Contains(normalized, "fullcalendar v") &&
		strings.Contains(normalized, "fullcalendar.io"):
		return true
	case strings.Contains(normalized, "fotorama") &&
		strings.Contains(normalized, "fotorama.io/license"):
		return true
	case strings.Contains(normalized, "gmaps.js") &&
		strings.Contains(normalized, "hpneo.github.com/gmaps"):
		return true
	case strings.Contains(normalized, "masonry packaged") &&
		strings.Contains(normalized, "masonry.desandro.com"):
		return true
	case strings.Contains(normalized, "jwplayer.version") ||
		(strings.Contains(normalized, "d.html5.version") &&
			strings.Contains(normalized, "jwplayer")):
		return true
	case strings.Contains(normalized, "filepond") &&
		strings.Contains(normalized, "pqina.nl/filepond"):
		return true
	case strings.Contains(normalized, "prototype javascript framework") &&
		strings.Contains(normalized, "prototypejs.org"):
		return true
	case strings.Contains(normalized, "script.aculo.us") &&
		strings.Contains(normalized, "effects.js"):
		return true
	case strings.Contains(normalized, "reveal.js") &&
		strings.Contains(normalized, "lab.hakim.se/reveal-js"):
		return true
	case strings.Contains(normalized, "camera slideshow") &&
		(strings.Contains(normalized, "pixedelic.com") ||
			strings.Contains(normalized, "jquery slideshow")):
		return true
	case strings.Contains(name, "jssor") &&
		strings.Contains(normalized, "jssor") &&
		(strings.Contains(normalized, "$jssorslider$") ||
			strings.Contains(normalized, "/*! jssor") ||
			strings.Contains(normalized, "jssor slider")):
		return true
	case strings.Contains(normalized, "mootools") &&
		(strings.Contains(normalized, "my object oriented javascript tools") ||
			strings.Contains(normalized, "mootools core") ||
			strings.Contains(normalized, "mootools more")):
		return true
	case strings.Contains(normalized, "less - leaner css") &&
		strings.Contains(normalized, "lesscss"):
		return true
	case strings.Contains(normalized, "uglifyjs") &&
		strings.Contains(normalized, "javascript parser") &&
		strings.Contains(normalized, "compressor") &&
		strings.Contains(normalized, "beautifier"):
		return true
	case strings.Contains(normalized, "@license uglifyweb") &&
		strings.Contains(normalized, "this file includes uglifyjs") &&
		strings.Contains(normalized, "es5-shim"):
		return true
	case strings.Contains(normalized, "window.__sharethis__") &&
		strings.Contains(normalized, "sharethis"):
		return true
	default:
		return false
	}
}

func javascriptFilePrefix(path string, limit int) (string, bool) {
	if limit <= 0 {
		return "", false
	}
	file, err := os.Open(path) // #nosec G304 -- reads indexed repo file at a path derived from the scan target, not user-supplied input
	if err != nil {
		return "", false
	}
	defer func() { _ = file.Close() }()

	buf := make([]byte, limit)
	n, err := file.Read(buf)
	if err != nil && n == 0 {
		return "", false
	}
	return string(buf[:n]), true
}

func isVendoredFPDFFile(path string) bool {
	name := strings.ToLower(filepath.Base(path))
	return name == "fpdf.php"
}

func isVendoredPEARFile(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext != ".php" {
		return false
	}
	normalized := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(normalized, "/pear/php/")
}

// oversizeSkipReason is the content skip reason for a parser file over the
// per-file read cap (#8986). It surfaces as skip_reason "content:oversize" on
// eshu_dp_discovery_files_skipped_total and as the discovery stats log key
// files_skipped.content.oversize.
const oversizeSkipReason = "oversize"

// SkippedOversizeFile is one parser file the git collector skipped because its
// discovered size is over shared.SourceReadCap (#8986). It carries the
// repository-relative path and the size, never the content or a host path.
type SkippedOversizeFile struct {
	RelativePath string `json:"relative_path"`
	SizeBytes    int64  `json:"size_bytes"`
}

// splitOversizeParserFiles removes every parser file whose discovered size is
// over capBytes (#8986) and returns the kept files and the removed ones as
// repository-relative paths with sizes. It must run before the import
// pre-scan: pre-scan reads every parser file and one read failure fails the
// whole snapshot, so a file over the cap left in the set would stop the
// repository from indexing. A file of unknown size (discovery.SizeUnavailable)
// stays; the capped reads in the parse and the fact stream refuse it if it is
// over. A Terraform state candidate stays too: the full discovery set still
// holds them, and the collector records only their metadata, never reading
// them whole. files is filtered in place.
func splitOversizeParserFiles(repoRoot string, files []discovery.FileWithSize, capBytes int64) ([]discovery.FileWithSize, []SkippedOversizeFile) {
	kept := files[:0]
	var oversize []SkippedOversizeFile
	for _, file := range files {
		if file.Size <= capBytes || isTerraformStateCandidateName(filepath.Base(file.Path)) {
			kept = append(kept, file)
			continue
		}
		relativePath, err := filepath.Rel(repoRoot, file.Path)
		if err != nil {
			relativePath = filepath.Base(file.Path)
		}
		oversize = append(oversize, SkippedOversizeFile{RelativePath: filepath.ToSlash(relativePath), SizeBytes: file.Size})
	}
	return kept, oversize
}

// addOversizeSkips records n parser files skipped over the read cap under the
// content skip reason oversizeSkipReason.
func addOversizeSkips(stats *discovery.DiscoveryStats, n int) {
	if n == 0 {
		return
	}
	if stats.FilesSkippedByContent == nil {
		stats.FilesSkippedByContent = make(map[string]int)
	}
	stats.FilesSkippedByContent[oversizeSkipReason] += n
}

// withOversizeDeltaTombstones adds every delta target skipped over the read cap
// to the delta's deleted paths (#8986). A delta carries only its changed
// files, so a target that grew past the cap would otherwise emit nothing and
// leave its earlier File node, entities, and content row served as current.
// Listing it as deleted makes the stream emit the file and content tombstones
// and the graph retract the file: the same end state as a full generation,
// where the file is absent.
func withOversizeDeltaTombstones(deleted []string, oversize []SkippedOversizeFile) []string {
	if len(oversize) == 0 {
		return deleted
	}
	for _, file := range oversize {
		deleted = append(deleted, file.RelativePath)
	}
	return sortUniquePathStrings(deleted)
}
