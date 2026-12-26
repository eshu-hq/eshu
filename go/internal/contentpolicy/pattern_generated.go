// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentpolicy

// DefaultContentStorePathPattern is the generated regular expression matching
// repository-relative paths governed by a non-store content-store policy in
// parser.DefaultRegistry(). Keep in sync with
// parser.DefaultRegistry().ContentStorePathPattern(); drift fails
// TestDefaultContentStorePathPatternMatchesGenerated.
const DefaultContentStorePathPattern = `(^|/)META-INF/([^/]+/)*[^/]*\.properties$|(^|/)WEB-INF/([^/]+/)*[^/]*\.properties$|(^|/)WEB-INF/([^/]+/)*web-[^/]*\.xml$|(^|/)WEB-INF/([^/]+/)*web\.xml$|(^|/)\.fvmrc$|(^|/)\.htaccess$|(^|/)\.npmrc$|(^|/)\.yarnrc\.yml$|(^|/)apache/([^/]+/)*[^/]*\.conf$|(^|/)apache2/([^/]+/)*[^/]*\.conf$|(^|/)apache2\.conf$|(^|/)application[^/]*\.properties$|(^|/)catalina\.properties$|(^|/)components\.xml$|(^|/)conf/([^/]+/)*[^/]*\.properties$|(^|/)conf\.d/[^/]*\.ini$|(^|/)config/([^/]+/)*[^/]*\.properties$|(^|/)context\.xml$|(^|/)cpanfile$|(^|/)database\.properties$|(^|/)datasource\.properties$|(^|/)global\.json$|(^|/)gradle-wrapper\.properties$|(^|/)hibernate\.properties$|(^|/)httpd/([^/]+/)*[^/]*\.conf$|(^|/)httpd\.conf$|(^|/)jdbc\.properties$|(^|/)log4j[^/]*\.properties$|(^|/)pages\.xml$|(^|/)php-fpm\.d/[^/]*\.conf$|(^|/)php\.ini$|(^|/)project/build\.properties$|(^|/)runtime\.txt$|(^|/)seam\.properties$|(^|/)server\.xml$|(^|/)src/main/resources/([^/]+/)*[^/]*\.properties$|\.cabal$|\.properties\.j2$|\.properties\.jinja$|\.properties\.jinja2$|\.tfvars$|\.tfvars\.json$|\.xml\.j2$|\.xml\.jinja$|\.xml\.jinja2$`

// DefaultContentStorePathPatternDigest is the lowercase hex SHA-256 digest of
// DefaultContentStorePathPattern.
const DefaultContentStorePathPatternDigest = "2c34bb0246f9a5885c163c3d049e55939e6ba684ba66a7417f7bda8348aef009"
