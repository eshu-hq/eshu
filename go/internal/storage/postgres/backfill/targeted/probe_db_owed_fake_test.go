// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package targeted_test

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

// probeOwedKey is the deferred_maintenance_reopen_owed primary key.
type probeOwedKey struct{ domain, scopeID, generationID string }

// probeOwedDomains are the relationship domains the owed set carries, in the
// root writer's domain order.
var probeOwedDomains = []string{"deployment_mapping", "code_import_repo_edge"}

// owedExec models the two owed statements the root seams send (#11728): the
// insert (ON CONFLICT DO NOTHING against committed rows minus this
// transaction's deletes, plus this transaction's own inserts) and the delete.
// The root SQL constants are unexported, so the statements are recognised by
// table and verb. An autocommit statement (stage nil) applies at once; a
// transaction's applies on Commit. ok is false for any other statement. The
// caller holds d.mu.
func (d *probeDB) owedExec(stage *probeStage, query string, args []any) (sql.Result, bool, error) {
	if !strings.Contains(query, "deferred_maintenance_reopen_owed") {
		return nil, false, nil
	}
	domain, _ := args[0].(string)
	scopes, _ := args[1].([]string)
	generations, _ := args[2].([]string)
	switch {
	case strings.Contains(query, "DELETE FROM deferred_maintenance_reopen_owed"):
		if stage == nil {
			return nil, true, fmt.Errorf("probeDB: owed delete outside a transaction")
		}
		d.events[d.pass] = append(d.events[d.pass], "owed_delete")
		for i := range scopes {
			key := probeOwedKey{domain: domain, scopeID: scopes[i], generationID: generations[i]}
			delete(stage.owedSet, key)
			stage.owedDel[key] = struct{}{}
			stage.owedDeletes = append(stage.owedDeletes, backfill.ScopeGenerationPartition{ScopeID: scopes[i], GenerationID: generations[i]})
		}
		return probeResult{affected: int64(len(scopes))}, true, nil
	case strings.Contains(query, "INSERT INTO deferred_maintenance_reopen_owed"):
		if stage == nil {
			d.events[d.pass] = append(d.events[d.pass], "owed_insert_autocommit")
			if d.failOwedAutocommitPass == d.pass {
				d.failOwedAutocommitPass = 0
				return nil, true, fmt.Errorf("probeDB: injected owed insert failure in pass %d", d.pass)
			}
		} else {
			d.events[d.pass] = append(d.events[d.pass], "owed_insert_tx")
		}
		since, _ := args[3].(time.Time)
		var affected int64
		for i := range scopes {
			key := probeOwedKey{domain: domain, scopeID: scopes[i], generationID: generations[i]}
			_, committed := d.owed[key]
			if stage == nil {
				if !committed {
					d.owed[key] = since
					affected++
				}
				continue
			}
			if _, deleted := stage.owedDel[key]; deleted {
				committed = false
			}
			if _, staged := stage.owedSet[key]; staged || committed {
				continue
			}
			stage.owedSet[key] = since
			affected++
		}
		return probeResult{affected: affected}, true, nil
	default:
		return nil, true, fmt.Errorf("probeDB: unrecognized owed statement: %s", firstLine(query))
	}
}

// owedPartitions returns the committed owed partitions of domain, sorted.
func (d *probeDB) owedPartitions(domain string) []backfill.ScopeGenerationPartition {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []backfill.ScopeGenerationPartition
	for key := range d.owed {
		if key.domain == domain {
			out = append(out, backfill.ScopeGenerationPartition{ScopeID: key.scopeID, GenerationID: key.generationID})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ScopeID != out[j].ScopeID {
			return out[i].ScopeID < out[j].ScopeID
		}
		return out[i].GenerationID < out[j].GenerationID
	})
	return out
}

// isOwed reports whether partition is owed in every relationship domain.
func (d *probeDB) isOwed(partition backfill.ScopeGenerationPartition) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, domain := range probeOwedDomains {
		if _, ok := d.owed[probeOwedKey{domain: domain, scopeID: partition.ScopeID, generationID: partition.GenerationID}]; !ok {
			return false
		}
	}
	return true
}

// owedStatements counts the owed writes pass sent.
func (d *probeDB) owedStatements(pass int) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := 0
	for _, event := range d.events[pass] {
		if strings.HasPrefix(event, "owed_") {
			n++
		}
	}
	return n
}

// probeContentFact is a content fact stored in partition i whose evidence is
// attributed to sourceRepo and names svc-<target>-repo.
func probeContentFact(factID string, i int, sourceRepo string, target int) []any {
	targetName := fmt.Sprintf("svc-%02d-repo", target)
	payload := fmt.Sprintf(
		`{"repo_id":%q,"artifact_type":"terraform","relative_path":"main.tf","content":"app_repo = \"%s\"","parsed_file_data":{"terraform_repo_references":[{"ref_kind":"app_repo","value":"%s","name":"%s"}]}}`,
		sourceRepo, targetName, targetName, targetName)
	return []any{
		factID, probeScope(i), probeGen(i), "content", "stable-" + factID, "v1", "git",
		int64(1), "high", "git", "src-" + factID, "", "", time.Unix(0, 0).UTC(), false, []byte(payload),
	}
}

func (d *probeDB) recordReplayFlag(stage *probeStage, args []any) sql.Result {
	scopes, _ := args[1].([]string)
	gens, _ := args[2].([]string)
	for i := range scopes {
		part := backfill.ScopeGenerationPartition{ScopeID: scopes[i], GenerationID: gens[i]}
		if stage == nil {
			d.replayFlags[d.pass] = append(d.replayFlags[d.pass], part)
		} else {
			stage.replayFlags = append(stage.replayFlags, part)
		}
	}
	return probeResult{affected: 0}
}

func (d *probeDB) seedOwed(partition backfill.ScopeGenerationPartition) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, domain := range probeOwedDomains {
		d.owed[probeOwedKey{domain: domain, scopeID: partition.ScopeID, generationID: partition.GenerationID}] = probeNow
	}
}

func (d *probeDB) factLoadCount(scopeID string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.factLoadCounts[scopeID]
}

func hasPartitionIn(list []backfill.ScopeGenerationPartition, want backfill.ScopeGenerationPartition) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func (d *probeDB) hasPhaseWrite(pass int, want backfill.ScopeGenerationPartition) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return hasPartitionIn(d.phaseWrites[pass], want)
}

func (d *probeDB) hasReplayFlag(pass int, want backfill.ScopeGenerationPartition) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return hasPartitionIn(d.replayFlags[pass], want)
}

func (d *probeDB) hasOwedDelete(pass int, want backfill.ScopeGenerationPartition) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return hasPartitionIn(d.owedDeletes[pass], want)
}
