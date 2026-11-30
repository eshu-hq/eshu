// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"fmt"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// classifyCache holds one audit.Classify result per distinct statement, keyed
// by its SQL text and its classifier argument view (audit.ClassifierArgsView).
// The probes, the tool replay and the seeded pairs record the same few
// hundred statement texts thousands of times; classifying each once keeps
// the package inside the race shard budget. Classify is a pure function of
// one statement, and Classify(a, b) equals audit.Union(Classify(a),
// Classify(b)): the first evidence of a store wins in both, and both sort the
// unresolved reasons.
type classifyCache struct {
	entries sync.Map // string -> *classifyCacheEntry

	mu         sync.Mutex
	mismatches []string
}

// classifyCacheEntry is one cached result, with the raw argument rendering of
// the statement that produced it and whether a second statement under the
// same key with different raw arguments has been classified live to confirm
// it.
type classifyCacheEntry struct {
	used     audit.Used
	rawArgs  string
	verified atomic.Bool
}

// classifyMemo is the package's one cache. TestMain fails the run when it
// recorded a mismatch.
var classifyMemo = &classifyCache{}

// classifyStatements is audit.Classify(statements...) through classifyMemo.
func classifyStatements(statements ...audit.Statement) audit.Used {
	return classifyMemo.classify(statements...)
}

// classify is audit.Classify(statements...) through c. The returned set is a
// fresh audit.Union, never a cached value.
func (c *classifyCache) classify(statements ...audit.Statement) audit.Used {
	parts := make([]audit.Used, 0, len(statements))
	for _, statement := range statements {
		parts = append(parts, c.one(statement))
	}
	return audit.Union(parts...)
}

// one returns the cached result of one statement. The first time a key meets
// a statement whose raw arguments differ from the cached one's, it also
// classifies that statement live and records a mismatch, so a classifier
// change that starts reading an argument the view leaves out fails the run
// instead of serving a stale result.
func (c *classifyCache) one(statement audit.Statement) audit.Used {
	key := classifyCacheKey(statement)
	raw := fmt.Sprintf("%#v", statement.Args)
	if cached, ok := c.entries.Load(key); ok {
		entry := cached.(*classifyCacheEntry)
		if raw != entry.rawArgs && entry.verified.CompareAndSwap(false, true) {
			if live := audit.Classify(statement); !reflect.DeepEqual(live, entry.used) {
				c.mismatch(fmt.Sprintf(
					"Classify cache: %.80q with args %s classifies to %v, but the cache holds %v from args %s",
					statement.SQL, raw, live, entry.used, entry.rawArgs))
			}
		}
		return entry.used
	}
	actual, _ := c.entries.LoadOrStore(key, &classifyCacheEntry{used: audit.Classify(statement), rawArgs: raw})
	return actual.(*classifyCacheEntry).used
}

// classifyCacheKey is the length-prefixed SQL text and the classifier view of
// the statement's arguments.
func classifyCacheKey(statement audit.Statement) string {
	return strconv.Itoa(len(statement.SQL)) + ":" + statement.SQL + audit.ClassifierArgsView(statement.SQL, statement.Args)
}

// plant stores used as the cached result of statement, for the seeded test.
func (c *classifyCache) plant(statement audit.Statement, used audit.Used) {
	c.entries.Store(classifyCacheKey(statement), &classifyCacheEntry{used: used, rawArgs: fmt.Sprintf("%#v", statement.Args)})
}

// mismatch records one cache mismatch for TestMain to fail on. A cache that
// shares classifyCacheKey (the kind canary's verdict cache) reports here.
func (c *classifyCache) mismatch(problem string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.mismatches = append(c.mismatches, problem)
}

// problems returns the recorded mismatches.
func (c *classifyCache) problems() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.mismatches...)
}

// classifyMemoProblems returns classifyMemo's recorded mismatches.
func classifyMemoProblems() []string { return classifyMemo.problems() }
