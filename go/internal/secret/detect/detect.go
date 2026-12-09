// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package detect

import (
	"regexp"
	"slices"
	"strings"
)

// The detector pattern is written once, as parts, so the SQL form and the RE2
// forms below cannot drift. The parts keep the POSIX bracket classes that
// Postgres ARE and Go RE2 both accept. Migration 235 (#8833) extends migration
// 138 with npmAuthIdent, JSON-quoted keys, URL userinfo, and HCL block openers.
const (
	// keyPrefixPattern matches a credential-named key, an optional closing
	// quote (a JSON-quoted key), its separator, and an optional opening quote.
	keyPrefixPattern = `(password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident)['"]?[[:space:]]*[:=][[:space:]]*['"]?`
	// valuePattern matches the literal a credential key assigns; a shorter
	// value is not a finding.
	valuePattern = `[A-Za-z0-9_./+=:@!#$%^-]{6,}`
	// shapePattern matches credentials that need no key: an AWS access key id,
	// a live Stripe key, a Slack token, and a PEM private-key header.
	shapePattern = `AKIA[0-9A-Z]{16}|sk_live_[A-Za-z0-9]{8,}|xox[baprs]-[A-Za-z0-9-]{10,}|-----BEGIN [A-Z ]*PRIVATE KEY-----`
	// userinfoPattern matches a user:password URL userinfo, with a scheme or
	// protocol-relative (//user:pass@host). A user alone is not matched.
	userinfoPattern = `//[^/?#@[:space:]:]+:[^/?#@[:space:]]+@`
	// blockOpenerPattern matches an HCL block or map opener whose key names a
	// secret (app_secrets = {), with the brace ending the line. ":" openers are
	// left out: JSON API schemas are full of "nextPageToken": {. The line end
	// is spelled \r?(\n|$), not a bare $, because the file prefilter runs the
	// pattern over the whole body, where $ is the end of the body only.
	blockOpenerPattern = `(password|passwd|pwd|api[_-]?key|apikey|token|secret|credential)s?[[:space:]]*=[[:space:]]*[{][ \t]*\r?(\n|$)`
)

// SQLPattern is the case-insensitive Postgres ARE pattern migration 235/467 applies
// in eshu_secret_line_findings (file prefilter, raw line prefilter, and ARN-sanitized
// line filter), each time OR'd with a MarkerPrefix substring test. The query package's
// hardcodedSecretSQLPattern is this constant.
const SQLPattern = keyPrefixPattern + valuePattern + `|` + shapePattern + `|` + userinfoPattern + `|` + blockOpenerPattern

// arnKeyPrefixPattern matches an optional credential-named key assignment
// immediately preceding an AWS Secrets Manager or KMS ARN reference so
// neutralizing the ARN clears its own key (e.g. api_key = "arn:...",
// KmsKeySecret = "arn:...") and prevents that key from shadowing the
// finding_kind of a real secret later on the same line (#12420).
const arnKeyPrefixPattern = `((password|passwd|pwd|api[_-]?key|apikey|token|secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident|credential)s?['"]?[[:space:]]*[:=][[:space:]]*['"]?)?`

// AWSARNReferencePattern is the case-insensitive Postgres ARE and Go RE2
// pattern matching AWS Secrets Manager and KMS resource ARN references
// (including an optional immediately-preceding secret-named key assignment,
// alternate partitions such as aws-us-gov and aws-cn, IAM wildcard segments,
// and CloudFormation/Terraform ${...} interpolation tokens). These ARNs are
// resource identifiers rather than hardcoded credential literals; neutralizing
// them before scanning prevents ":secret:<name>" inside the ARN and
// assignments such as SecretArn, api_key, or KmsKeySecret from producing false
// positives or shadowing the kind of any real hardcoded secret on the same
// line (#12420, migration 467).
const AWSARNReferencePattern = arnKeyPrefixPattern + `arn:(aws(-[a-z0-9-]+)?|\$\{[A-Za-z0-9_.:-]+\}):(secretsmanager|kms):([a-z0-9*-]*|\$\{[A-Za-z0-9_.:-]+\}):([0-9*]*|\$\{[A-Za-z0-9_.:-]+\}):(secret|key|alias)[:/][A-Za-z0-9_./+=:@*-]*`

// BlockOpenerPattern is the HCL block-opener part of SQLPattern. A line that
// matches it names a secret block but carries no value; the
// eshu_dp_content_policy_raw_rows gauge leaves such lines out.
const BlockOpenerPattern = blockOpenerPattern

// MarkerPattern matches a REDACTED_<finding_kind> marker for any of the six
// kinds; REDACTED_value does not match it.
const MarkerPattern = MarkerPrefix + `(aws_access_key|private_key|slack_token|api_token|password_literal|secret_literal)`

// MarkerPrefix opens every REDACTED_<finding_kind> marker the content-store
// redactors write. Migration 235 gates a line on a case-sensitive substring
// test for it, OR'd with SQLPattern, instead of a regex alternative: the
// case-insensitive alternative inside the ARE gate cost 66% more derivation
// time than the substring test (#8833 measurement).
const MarkerPrefix = "REDACTED_"

// SpaceClass is the whitespace class the Go-only regular expressions use where
// SQLPattern says [[:space:]]. Postgres ARE [[:space:]] on a UTF8 database
// matches U+2003 and U+3000 (measured on 18.6), which RE2's ASCII-only
// [[:space:]] does not. The class keeps the POSIX set (RE2's [[:space:]] has \v;
// Go's \s does not) and adds every Unicode Zs space (U+00A0 included, which
// Postgres does not match), NEL, and the line and paragraph separators. A
// superset is safe here because it can only redact more than the migration
// flags. It is substituted at compile time only: SQLPattern and the arm sources
// keep the migration's bytes.
const SpaceClass = `[[:space:]\p{Zs}\x{85}\x{2028}\x{2029}]`

const postgresSpaceClass = `[[:space:]]`

// goPattern rewrites a Postgres pattern part for RE2: the case-insensitive flag
// and the superset space class.
func goPattern(postgres string) string {
	return "(?i)" + strings.ReplaceAll(postgres, postgresSpaceClass, SpaceClass)
}

// kindArm is one WHEN arm of the migration 138 CASE.
type kindArm struct {
	regex *regexp.Regexp
	kind  string
}

// kindArmSources lists the CASE arms in migration 235 order. The marker arm
// comes first, one arm per kind, so a redacted line keeps the kind its raw line
// had; REDACTED_value matches none of them. The migration 138 arms follow
// unchanged, so every line 138 classified keeps its kind. The extras' arms come
// last.
var kindArmSources = []ArmSource{
	{MarkerPrefix + `aws_access_key`, "aws_access_key", true},
	{MarkerPrefix + `private_key`, "private_key", true},
	{MarkerPrefix + `slack_token`, "slack_token", true},
	{MarkerPrefix + `api_token`, "api_token", true},
	{MarkerPrefix + `password_literal`, "password_literal", true},
	{MarkerPrefix + `secret_literal`, "secret_literal", true},
	{`AKIA[0-9A-Z]{16}`, "aws_access_key", false},
	{`-----BEGIN [A-Z ]*PRIVATE KEY-----`, "private_key", false},
	{`xox[baprs]-[A-Za-z0-9-]{10,}`, "slack_token", false},
	{`(api[_-]?key|apikey|token)[[:space:]]*[:=]`, "api_token", false},
	{`(password|passwd|pwd)[[:space:]]*[:=]`, "password_literal", false},
	{`(secret|client[_-]?secret|private[_-]?key|authorization)[[:space:]]*[:=]`, "secret_literal", false},
	{`(api[_-]?key|apikey|token)s?['"]?[[:space:]]*[:=]`, "api_token", false},
	{`(password|passwd|pwd)s?['"]?[[:space:]]*[:=]`, "password_literal", false},
	{`(secret|client[_-]?secret|private[_-]?key|authorization|npm[_-]?auth[_-]?ident|credential)s?['"]?[[:space:]]*[:=]`, "secret_literal", false},
	{userinfoPattern, "password_literal", false},
}

// ArmSource is one WHEN arm of the derivation CASE: its regular expression in
// Postgres syntax, the kind it names, and whether the migration applies it
// with the case-sensitive ~ (the marker arms, ruling-2 on #8833) instead of ~*.
type ArmSource struct {
	Regex         string
	Kind          string
	CaseSensitive bool
}

var (
	kindArms = func() []kindArm {
		arms := make([]kindArm, 0, len(kindArmSources))
		for _, source := range kindArmSources {
			pattern := goPattern(source.Regex)
			if source.CaseSensitive {
				pattern = source.Regex
			}
			arms = append(arms, kindArm{regex: regexp.MustCompile(pattern), kind: source.Kind})
		}
		return arms
	}()
	// spanPattern captures the value of a key match in group 2 so the redactor
	// can replace the value alone; a shape, userinfo, or block-opener match has
	// no group. A marker is not a credential and is not a span.
	spanPattern = regexp.MustCompile(goPattern(keyPrefixPattern + "(" + valuePattern + ")|" + shapePattern + "|" + userinfoPattern + "|" + blockOpenerPattern))
	// awsARNReferencePattern matches AWS Secrets Manager and KMS ARN references
	// (plus any immediately-preceding credential-named key assignment)
	// neutralized before span extraction and classification (#12420).
	awsARNReferencePattern = regexp.MustCompile(goPattern(AWSARNReferencePattern))
)

// ArmSources returns the derivation CASE arms in order, so a test can compare
// them with the migration text and the legacy scan can render them.
func ArmSources() []ArmSource {
	out := make([]ArmSource, len(kindArmSources))
	copy(out, kindArmSources)
	return out
}

// Kinds returns the six finding kinds in CASE order of first appearance.
func Kinds() []string {
	kinds := make([]string, 0, 6)
	for _, arm := range kindArms {
		if !slices.Contains(kinds, arm.kind) {
			kinds = append(kinds, arm.kind)
		}
	}
	return kinds
}

// Finding returns the finding kind migration 467 stores for one line, or ""
// when the line is no finding: after neutralizing AWS Secrets Manager / KMS
// ARN references, the line gate (a MarkerPrefix substring or an SQLPattern
// match on the sanitized line) must pass and the CASE must name a kind.
func Finding(line string) string {
	scanLine := maskAWSARNReferences(line)
	if !strings.Contains(scanLine, MarkerPrefix) && len(spansFromScanLine(line, scanLine)) == 0 {
		return ""
	}
	return classifyScanLine(scanLine)
}

// Classify returns the finding kind migration 467 gives one line, or "" when no
// arm matches. It neutralizes AWS Secrets Manager and KMS ARN references (and
// any immediately-preceding credential-named key assignment) before running
// the CASE arms so ":secret:" inside an ARN or the ARN's own key cannot
// trigger or shadow a sibling credential's kind. It is the CASE only: the line
// gate is Finding.
func Classify(line string) string {
	return classifyScanLine(maskAWSARNReferences(line))
}

func classifyScanLine(scanLine string) string {
	for _, arm := range kindArms {
		if arm.regex.MatchString(scanLine) {
			return arm.kind
		}
	}
	return ""
}

// Span is a byte range of one line that holds a credential. For a key match it
// is the value and IsKey is true; KeyStart and KeyEnd bound the key word, and
// SepEnd is the end of the separator and the white space after it, before an
// opening quote. For a value-shape match it is the whole shape.
type Span struct {
	Start, End int
	IsKey      bool
	KeyStart   int
	KeyEnd     int
	SepEnd     int
}

// Spans returns the credential spans SQLPattern matches in one line: the
// value (with the key geometry) for a key match, the whole shape for a
// value-shape match. AWS Secrets Manager and KMS ARN references are masked with
// same-length inert bytes before matching so ARNs never produce spans while
// remaining byte offsets on the line stay exact (#12420).
// The Go and Postgres engines differ in both directions: Go (?i) folds U+017F
// and U+212A where Postgres in a C collation does not, and Postgres
// [[:space:]] matches U+2003 and U+3000 where RE2's does not. SpaceClass makes
// the second direction a superset; the first already is one. The engine-parity
// corpus test in #8833 must include Unicode spaces and the fold-sensitive runes.
func Spans(line string) []Span {
	if !mayMatch(line) {
		return nil
	}
	return spansFromScanLine(line, maskAWSARNReferences(line))
}

func spansFromScanLine(rawLine, scanLine string) []Span {
	if !mayMatch(rawLine) {
		return nil
	}
	matches := spanPattern.FindAllStringSubmatchIndex(scanLine, -1)
	spans := make([]Span, 0, len(matches))
	for _, match := range matches {
		// Group 1 is the key word inside keyPrefixPattern; group 2 is the value.
		if match[4] >= 0 {
			sepEnd := match[4]
			if sepEnd > match[0] && (scanLine[sepEnd-1] == '"' || scanLine[sepEnd-1] == '\'') {
				sepEnd--
			}
			spans = append(spans, Span{
				Start: match[4], End: match[5], IsKey: true,
				KeyStart: match[2], KeyEnd: match[3], SepEnd: sepEnd,
			})
			continue
		}
		start := match[0]
		if strings.HasPrefix(scanLine[start:], "//") {
			// A userinfo span starts at its URL scheme, so a redactor that
			// replaces from the span start leaves no "https:" stub behind.
			for start > 0 && scanLine[start-1] == ':' {
				start--
				for start > 0 && isSchemeByte(scanLine[start-1]) {
					start--
				}
				break
			}
		}
		spans = append(spans, Span{Start: start, End: match[1]})
	}
	return spans
}

// maskAWSARNReferences replaces every AWS Secrets Manager or KMS ARN reference
// (and any immediately-preceding credential-named key assignment) in line with
// same-length ';' bytes. ';' is outside valuePattern, space, quotes,
// shapePattern, blockOpenerPattern, and MarkerPrefix, so an ARN value (even if
// its name contains REDACTED_ or it is assigned to a secret-named key) stops
// matching and cannot shadow a sibling secret's finding_kind while every other
// byte offset on the line remains unchanged.
func maskAWSARNReferences(line string) string {
	if !containsASCIIFoldARNPrefix(line) {
		return line
	}
	matches := awsARNReferencePattern.FindAllStringIndex(line, -1)
	if len(matches) == 0 {
		return line
	}
	buf := []byte(line)
	for _, m := range matches {
		for i := m[0]; i < m[1]; i++ {
			buf[i] = ';'
		}
	}
	return string(buf)
}

func containsASCIIFoldARNPrefix(line string) bool {
	if len(line) < 4 {
		return false
	}
	for i := 0; i <= len(line)-4; i++ {
		if (line[i] == 'a' || line[i] == 'A') &&
			(line[i+1] == 'r' || line[i+1] == 'R') &&
			(line[i+2] == 'n' || line[i+2] == 'N') &&
			line[i+3] == ':' {
			return true
		}
	}
	return false
}

func isSchemeByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '+' || b == '.' || b == '-'
}

// matchWords are lowercase substrings every SQLPattern match contains: the
// credential key words and the value-shape anchors. A line holding none of
// them cannot match, so Spans skips the regular expression, which costs about
// 80 ns per byte, for the common clean line.
var matchWords = []string{
	"pass", "pwd", "key", "token", "secret", "authorization", "akia", "sk_live_", "xox", "-----begin",
	"ident", "credential", "//",
}

func mayMatch(line string) bool {
	// A non-ASCII byte skips nothing: Go (?i) folds U+017F to s and U+212A to k,
	// which strings.ToLower does not, so the lowercase test below is only a
	// superset for ASCII lines.
	for i := 0; i < len(line); i++ {
		if line[i] >= 0x80 {
			return true
		}
	}
	lower := strings.ToLower(line)
	for _, word := range matchWords {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}
