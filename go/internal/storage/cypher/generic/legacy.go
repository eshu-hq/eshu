// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

// rulePackAdoptPredicate matches this writer's rule_pack or a legacy row that
// never stamped one. coalesce keeps the WHERE clause conjunctive so retract
// stays index-friendly. Callers must already fence on the same evidence_source
// so a foreign writer is never adopted.
func rulePackAdoptPredicate(prop string) string {
	return "coalesce(" + prop + ", $rule_pack) = $rule_pack"
}
