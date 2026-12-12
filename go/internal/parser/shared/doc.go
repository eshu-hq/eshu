// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package shared contains dependency-safe helper contracts for language-owned
// parser packages.
//
// The package exists so child parser packages can share payload helpers,
// tree-sitter node helpers, source reads, small value utilities, and parser
// options without importing the parent parser dispatcher. Its helpers are
// language-neutral and preserve the payload shape consumed by collector
// materialization. WalkNamed uses one tree-sitter cursor per traversal so
// repo-scale parser pre-scans do not allocate a NamedChildren slice at every
// node. Go semantic-root options preserve the empty-method-list
// convention for imported package interface escapes without known method sets,
// explicit method lists for same-repository package contracts, and qualified
// method-call roots for imported package receiver types. Options carry the
// opt-in value-flow gate plus the stable repository and package identity
// required for durable FunctionIDs, while bucket sorting keeps the parent
// parser's line-number then name ordering contract. The ImportFlag constants
// name the optional type_only, deferred, and inferred keys a language parser
// sets on an "imports" entry; a flag is present only when true.
//
// FixtureDirPattern and InFixtureDir name the one path rule that keeps a
// package manifest under a test, tests, fixtures, testdata, or examples
// directory from being a package producer (#8223, #8244). The pattern is ASCII
// bracket classes with no case-fold flag, so PostgreSQL's !~ and Go's regexp
// agree; the producer anchors in SQL and the composer and JavaScript parsers
// all apply this one constant.
//
// CyclomaticComplexity is the shared McCabe complexity walker. It counts
// decision points from a BranchNodeSet so every tree-sitter language computes
// real complexity from data tables rather than per-language traversal code.
//
// ReadSource and ReadSourceWithOriginal are the single physical-read chokepoint every child parser package
// calls. Every buffer it returns passes through NormalizeLineEndings, which
// rewrites carriage returns to '\n' in a source that contains no '\n' at all
// and returns every other source byte-identical, so no language parser in this
// tree ever has to handle a classic-Mac line ending itself (#6306). The rule is
// file-scoped on purpose: a '\r' in a file that already has newlines is data
// or half a CRLF pair, not a terminator, and rewriting it would change a
// literal's parsed value. PrimeSource/ClearSource let Engine.ParsePath cache one file's bytes
// for the duration of a single call so the dispatched language parser and the
// engine's post-parse content-metadata inference share one os.ReadFile instead
// of each reading independently. Callers of PrimeSource MUST pair it with
// ClearSource (typically via defer) so the cache entry does not leak past the
// call that primed it and is not left stale for a later, non-overlapping
// parse of the same path. The cache is a mutex-guarded, reference-counted map
// keyed by absolute path: PrimeSource follows first-writer-wins (a second
// concurrent prime for the same path increments the refcount but never
// replaces the already-cached bytes) and ClearSource only deletes the entry
// once every reference has been released. This makes concurrent ParsePath
// calls on the SAME path torn-read-safe by design: they intentionally share
// one consistent snapshot for as long as any of them are in flight, and
// neither call can overwrite the other's snapshot or delete it out from
// under the other mid-parse.
//
// ReadSource also enforces the per-file read cap, MaxSourceBytes (#8986): a
// file over SourceReadCap, read from disk or primed, returns an error wrapping
// ErrSourceTooLarge and never reaches a parser. ReadFileCapped is the capped
// read the git collector also uses for parse and content-stream bodies.
//
// ApplyPathEnvironment sets "environment" on the rows of the buckets a parser
// names when the file sits under a directory that declares one
// (environment.FromPath: overlays/<env>, environments/<env>, envs/<env>). It
// reads only the part of the path below Options.RepoRoot, so the directory an
// operator cloned into never names an environment, and it leaves the key
// absent when the layout declares nothing.
package shared
