// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"regexp"
	"strings"
)

// Mutation writes (the #10880 arbiter ruling on
// operator.repository_catalog.lookup, writes). The audit's scope is reads, but
// a recorded statement can write: an admin route claims an idempotency key or
// records a watermark through the same handle its reads use. A write is not a
// read of its target, and a statement shape the audit did not decide about
// must not pass silently, so a recorded DML statement (INSERT, UPDATE, DELETE,
// MERGE, TRUNCATE, also after a WITH list or as a data-modifying CTE) is
// unresolved unless a mutationWrites pin names it. A pin exempts the write's
// TARGET only: every other relation the statement names (an INSERT ... SELECT
// source, an UPDATE ... FROM, a DELETE ... USING, a MERGE ... USING source) is
// still classified as a read. A pin's fragment must start at the write's verb,
// so one pin exempts one write, not every write to its target. A census
// fragment is never checked.
//
// Named limits, all latent (no probed statement uses them): TRUNCATE a, b
// checks only its first target, so a later one is neither pinned nor
// reported; and COPY ... FROM, SELECT ... INTO, a DO block, and a call to a
// function or procedure that writes are not detected as writes at all.

// mutationWrite pins one recorded write statement.
type mutationWrite struct {
	// statement is a whitespace-normalized fragment that identifies the
	// statement, as normalizeSpace writes it, matched against the masked
	// statement: SQL only, no comment and no string literal content.
	statement string
	// target is the table the statement writes.
	target string
	// reason says why the write sits on a probed route.
	reason string
}

// mutationWrites is the pinned list of write statements probed routes send.
// Each entry needs a reason, and TestEveryMutationWritePinIsExercised fails on
// an entry no probe exercises.
var mutationWrites = []mutationWrite{
	{
		statement: "INSERT INTO admin_replay_requests (idempotency_key, request_fingerprint, status, created_at)",
		target:    "admin_replay_requests",
		reason:    "a keyed admin mutation claims its Idempotency-Key on the shared replay ledger before it runs",
	},
	{
		statement: "INSERT INTO governance_audit_events (",
		target:    "governance_audit_events",
		reason:    "an admin route appends its governance audit event (a refused selector, an accepted mutation)",
	},
	{
		statement: "INSERT INTO repository_reindex_requests",
		target:    "repository_reindex_requests",
		reason:    "a repository-scoped reindex records one watermark per resolved repository scope",
	},
	{
		statement: "INSERT INTO repository_retirements",
		target:    "repository_retirements",
		reason:    "a repository retirement marks one pending tombstone row per resolved repository",
	},
	{
		statement: "INSERT INTO runtime_ingester_control",
		target:    "runtime_ingester_control",
		reason:    "a workspace reindex records the fleet reindex watermark",
	},
}

// unpinnedWriteReason is the unresolved reason for a write no pin names.
const unpinnedWriteReason = "write statement on a probed route; a write is not a read, " +
	"so pin it in mutationWrites with its target and a reason"

// dmlVerb finds a DML keyword. UPDATE is confirmed by writeTarget, which
// rejects a row lock (FOR UPDATE, FOR NO KEY UPDATE) and an upsert action
// (DO UPDATE SET).
var dmlVerb = regexp.MustCompile(`(?i)\b(?:insert\s+into|delete\s+from|merge\s+into|update|truncate)\b`)

// dmlWrite is one write a statement makes.
type dmlWrite struct {
	verb, target string
	// at is the index of the verb, where a pin's fragment must start.
	at int
	// pos is the index of the target name, the position relationsOf gives the
	// same name when the verb is DELETE FROM.
	pos int
}

// writesOf returns the writes of a masked statement and the relations its
// DELETE ... USING and MERGE ... USING clauses read, with a problem for a
// write it cannot parse.
func writesOf(masked string) (writes []dmlWrite, reads []relationRef, problems []string) {
	for _, loc := range dmlVerb.FindAllStringIndex(masked, -1) {
		verb := strings.ToLower(strings.Join(strings.Fields(masked[loc[0]:loc[1]]), " "))
		if verb == "update" && !updateStatement(masked, loc[0]) {
			continue
		}
		i := skipSpaces(masked, loc[1])
		for _, word := range []string{"table", "only"} {
			if (word != "table" || verb == "truncate") && hasWordAt(masked, i, word) {
				i = skipSpaces(masked, i+len(word))
			}
		}
		name := identifier.FindString(masked[i:])
		if name == "" {
			problems = append(problems, "unparseable "+strings.ToUpper(verb)+" target: "+firstLine(masked[i:]))
			continue
		}
		writes = append(writes, dmlWrite{verb: verb, target: strings.ToLower(strings.TrimPrefix(name, "public.")), at: loc[0], pos: i})
		end := i + len(name)
		if verb == "update" && !hasWordAt(masked, skipAlias(masked, end), "set") {
			// An UPDATE whose target is not followed by SET is not a statement
			// the classifier can read; fail closed rather than guess.
			problems = append(problems, "UPDATE with no SET after its target: "+firstLine(masked[loc[0]:]))
		}
		if verb == "delete from" || verb == "merge into" {
			if at := skipAlias(masked, end); hasWordAt(masked, at, "using") {
				got, problem := parseItems(masked, at+len("using"), verb == "delete from")
				reads = append(reads, got...)
				if problem != "" {
					problems = append(problems, problem)
				}
			}
		}
	}
	return writes, reads, problems
}

// updateStatement reports whether the UPDATE at at opens an UPDATE statement:
// the word before it is not FOR, KEY (a row lock), DO (an upsert action) or
// THEN (a MERGE action).
func updateStatement(masked string, at int) bool {
	prev := lastNonSpace(masked, at)
	start := prev + 1
	for start > 0 && isWordByte(masked[start-1]) {
		start--
	}
	switch strings.ToLower(masked[start : prev+1]) {
	case "for", "key", "do", "then":
		return false
	}
	return true
}

// aliasStops are the words that may follow a write target and are not its
// alias.
var aliasStops = map[string]struct{}{
	"set": {}, "using": {}, "where": {}, "returning": {}, "values": {}, "select": {}, "default": {},
	"on": {}, "overriding": {}, "with": {}, "cascade": {}, "restrict": {}, "restart": {}, "continue": {},
}

// skipAlias returns the index after an optional alias (AS name or a bare
// name) that follows a write target ending at end.
func skipAlias(masked string, end int) int {
	i := skipSpaces(masked, end)
	if hasWordAt(masked, i, "as") {
		i = skipSpaces(masked, i+len("as"))
	} else if word := strings.ToLower(identifier.FindString(masked[i:])); word == "" {
		return i
	} else if _, stop := aliasStops[word]; stop {
		return i
	}
	alias := identifier.FindString(masked[i:])
	return skipSpaces(masked, i+len(alias))
}

// checkWrites applies the write rule to a recorded statement. It returns the
// reads the write clauses add, the positions of every pinned write target (so
// a DELETE FROM target is not read as a FROM item), and problems extended by
// one entry per unpinned or unparseable write.
func checkWrites(masked string, pins []mutationWrite, problems []string) ([]relationRef, map[int]bool, []string) {
	writes, reads, writeProblems := writesOf(masked)
	problems = append(problems, writeProblems...)
	if len(writes) == 0 {
		return reads, nil, problems
	}
	targets := map[int]bool{}
	for _, write := range writes {
		if pinnedWrite(pins, masked, write) {
			targets[write.pos] = true
			continue
		}
		problems = append(problems, unpinnedWriteReason+" ("+strings.ToUpper(write.verb)+" "+write.target+")")
	}
	return reads, targets, problems
}

// pinnedWrite reports whether a pin names the write's target and its fragment
// starts at the write's verb in the normalized masked statement. Anchoring the
// fragment at the verb keeps one pin from exempting a second write to the
// same target elsewhere in the statement.
func pinnedWrite(pins []mutationWrite, masked string, write dmlWrite) bool {
	var normalized string
	for _, pin := range pins {
		if pin.target != write.target {
			continue
		}
		if normalized == "" {
			normalized = normalizeSpace(masked[write.at:])
		}
		if strings.HasPrefix(normalized, pin.statement) {
			return true
		}
	}
	return false
}
