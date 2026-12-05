// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package linksfreshnessstore_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
)

// TestSlotLockClassDiffersFromTreeKeys derives every two-integer advisory
// lock class in the Go module from the code (review P3(f): no hand-kept list)
// and checks the full-link slot class against each. Single-bigint keys are a
// separate key space and are not compared.
func TestSlotLockClassDiffersFromTreeKeys(t *testing.T) {
	l := openLedgerDB(t)
	root, self := goModuleRoot(t)
	classes, unresolved := scanAdvisoryClasses(t, root, self)
	if len(unresolved) > 0 {
		t.Fatalf("advisory lock sites whose class the scan cannot resolve (teach the scan, do not skip them):\n%s",
			strings.Join(unresolved, "\n"))
	}
	if len(classes) < 4 {
		t.Fatalf("scan found only %d two-integer lock classes; the tree has at least four (schema bootstrap, shared projection leases, content search finalizer, deferred maintenance)", len(classes))
	}
	if hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass); len(hits) > 0 {
		t.Fatalf("slot lock class %d collides with %v", linksfreshnessstore.SlotLockClass, hits)
	}
	for _, c := range classes {
		t.Logf("class site: %s", c.site)
	}
	t.Logf("checked %d two-integer advisory lock classes", len(classes))
}

// TestSearchIndexRetentionLockClassDiffersFromTreeKeys runs the same scan for
// the #7427 search index pre-delete class: its own sites must resolve to
// indexretention.LockClass, and no other two-integer site in the module may
// evaluate to it.
func TestSearchIndexRetentionLockClassDiffersFromTreeKeys(t *testing.T) {
	l := openLedgerDB(t)
	root, self := goModuleRoot(t)
	classes, unresolved := scanAdvisoryClasses(t, root, self)
	if len(unresolved) > 0 {
		t.Fatalf("advisory lock sites the scan cannot resolve:\n%s", strings.Join(unresolved, "\n"))
	}
	leaf := filepath.Join(root, "internal", "storage", "postgres", "search", "index", "retention") + string(filepath.Separator)
	var others []lockClass
	own := 0
	for _, c := range classes {
		if strings.HasPrefix(c.site, leaf) {
			if c.integer == nil || *c.integer != indexretention.LockClass {
				t.Fatalf("search index pre-delete site %s does not take class %d", c.site, indexretention.LockClass)
			}
			own++
			continue
		}
		others = append(others, c)
	}
	if own < 2 {
		t.Fatalf("scan found %d search index pre-delete lock sites, want the batch and the prune try-locks", own)
	}
	if hits := l.collisions(t, append(others, lockClass{site: "links slot class", integer: ptrInt64(linksfreshnessstore.SlotLockClass)}), indexretention.LockClass); len(hits) > 0 {
		t.Fatalf("search index pre-delete lock class %d collides with %v", indexretention.LockClass, hits)
	}
}

// TestSlotLockClassScanSeesAPlantedCollision is the seeded RED of the check
// above: a scratch tree with a SQL file and a Go file that each take the
// slot class must be reported.
func TestSlotLockClassScanSeesAPlantedCollision(t *testing.T) {
	l := openLedgerDB(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "planted.sql"),
		[]byte(fmt.Sprintf("-- planted\nSELECT pg_advisory_xact_lock(%d, 1);\n", linksfreshnessstore.SlotLockClass)), 0o644); err != nil {
		t.Fatalf("plant sql: %v", err)
	}
	goSrc := fmt.Sprintf(`package planted

const plantedClass = %d

const plantedQuery = "SELECT pg_try_advisory_xact_lock($1, $2)"

func take(db interface{ Exec(string, ...any) }) { db.Exec(plantedQuery, plantedClass, 1) }
`, linksfreshnessstore.SlotLockClass)
	if err := os.WriteFile(filepath.Join(dir, "planted.go"), []byte(goSrc), 0o644); err != nil {
		t.Fatalf("plant go: %v", err)
	}
	classes, unresolved := scanAdvisoryClasses(t, dir, "")
	if len(unresolved) > 0 {
		t.Fatalf("planted sites unresolved: %v", unresolved)
	}
	if hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass); len(hits) != 2 {
		t.Fatalf("planted collisions found = %v, want the SQL and the Go site", hits)
	}
}

// TestSlotLockClassScanSeesAPlantedHelperParamCollision verifies that an
// unexported package-local helper passing its lock-class parameter to a
// two-integer advisory lock resolves every caller in the package, catches a
// planted collision through a caller, and fails closed on unresolvable callers,
// zero callers, exported helpers, function-value escapes, reassigned params,
// and local variables shadowing a package constant.
func TestSlotLockClassScanSeesAPlantedHelperParamCollision(t *testing.T) {
	l := openLedgerDB(t)

	writeFile := func(t *testing.T, dir, name, content string) {
		t.Helper()
		fullPath := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", name, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	const helperSrc = `package planted

func withPlantedLock(db interface{ Exec(string, ...any) }, lockClass, lockID int) {
	db.Exec("SELECT pg_try_advisory_lock($1, $2)", lockClass, lockID)
}
`

	t.Run("planted_collision_through_helper_param", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		// Deliberately contains neither "advisory" nor "const" so the scan must
		// inspect all non-test package files for callers of the helper.
		writeFile(t, dir, "safe_caller.go", `package planted

func runSafe(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, 9999, 1)
}
`)
		writeFile(t, dir, "colliding_caller.go", fmt.Sprintf(`package planted

const collidingClass = %d

func runColliding(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, collidingClass, 2)
}
`, linksfreshnessstore.SlotLockClass))

		classes, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) > 0 {
			t.Fatalf("planted helper sites unresolved: %v", unresolved)
		}
		if len(classes) != 2 {
			t.Fatalf("resolved classes = %d, want 2 (one per caller)", len(classes))
		}
		hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass)
		if len(hits) != 1 {
			t.Fatalf("planted helper collisions = %v, want 1", hits)
		}
		if !strings.Contains(hits[0], "colliding_caller.go") {
			t.Fatalf("planted helper collision %q does not identify colliding_caller.go", hits[0])
		}
	})

	t.Run("unresolvable_caller_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "good_caller.go", `package planted

func runGood(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, 9999, 1)
}
`)
		writeFile(t, dir, "dynamic_caller.go", `package planted

func dynamicClass() int { return 9998 }

func runDynamic(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, dynamicClass(), 2)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected unresolvable dynamic caller to fail scan")
		}
	})

	t.Run("zero_caller_helper_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected helper with zero callers to be marked unresolved")
		}
	})

	t.Run("exported_helper_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", `package planted

func WithExportedLock(db interface{ Exec(string, ...any) }, lockClass, lockID int) {
	db.Exec("SELECT pg_try_advisory_lock($1, $2)", lockClass, lockID)
}

func runLocal(db interface{ Exec(string, ...any) }) {
	WithExportedLock(db, 9999, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected exported helper parameter to be marked unresolved")
		}
	})

	t.Run("helper_used_as_value_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "callers.go", `package planted

var leaked = withPlantedLock

func runSafe(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, 9999, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected helper referenced as function value to be marked unresolved")
		}
	})

	t.Run("reassigned_param_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", `package planted

func dynamicClass() int { return 9998 }

func withMutatedLock(db interface{ Exec(string, ...any) }, lockClass, lockID int) {
	lockClass = dynamicClass()
	db.Exec("SELECT pg_try_advisory_lock($1, $2)", lockClass, lockID)
}

func runSafe(db interface{ Exec(string, ...any) }) {
	withMutatedLock(db, 9999, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected reassigned helper parameter to be marked unresolved")
		}
	})

	t.Run("local_shadow_of_package_const_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "shadow_caller.go", `package planted

const safeClass = 9999

func dynamicClass() int { return 9998 }

func runShadowed(db interface{ Exec(string, ...any) }) {
	safeClass := dynamicClass()
	withPlantedLock(db, safeClass, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected local variable shadowing package const to be marked unresolved")
		}
	})

	t.Run("helper_self_shadow_with_safe_sibling_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "safe_caller.go", `package planted

func runSafe(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, 9999, 1)
}
`)
		writeFile(t, dir, "shadow_caller.go", fmt.Sprintf(`package planted

func runShadowed(db interface{ Exec(string, ...any) }) {
	withPlantedLock := withPlantedLock
	withPlantedLock(db, %d, 1)
}
`, linksfreshnessstore.SlotLockClass))
		classes, unresolved := scanAdvisoryClasses(t, dir, "")
		hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass)
		if len(unresolved) == 0 {
			t.Fatalf("expected self-shadowed helper call to fail closed as unresolved, got classes=%d hits=%v", len(classes), hits)
		}
	})

	t.Run("helper_inner_block_shadow_after_colliding_call_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "safe_caller.go", `package planted

func runSafe(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, 9999, 1)
}
`)
		writeFile(t, dir, "inner_shadow_caller.go", fmt.Sprintf(`package planted

func runInnerShadow(db interface{ Exec(string, ...any) }, cond bool) {
	withPlantedLock(db, %d, 1)
	if cond {
		withPlantedLock := 1
		_ = withPlantedLock
	}
}
`, linksfreshnessstore.SlotLockClass))
		classes, unresolved := scanAdvisoryClasses(t, dir, "")
		hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass)
		if len(unresolved) == 0 {
			t.Fatalf("expected colliding call before inner-block helper shadow to fail closed as unresolved, got classes=%d hits=%v", len(classes), hits)
		}
	})

	t.Run("selector_field_matching_unexported_const_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "selector_caller.go", `package planted

const safeClass = 9999

type lockCfg struct {
	safeClass int
}

var cfg lockCfg

func runSelector(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, cfg.safeClass, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected dynamic struct-field selector cfg.safeClass matching unexported const to be marked unresolved")
		}
	})

	t.Run("selector_field_matching_exported_const_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "selector_caller.go", `package planted

const ExportedClass = 9999

type lockCfg struct {
	ExportedClass int
}

var cfg lockCfg

func runSelector(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, cfg.ExportedClass, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected dynamic struct-field selector cfg.ExportedClass matching exported const to be marked unresolved")
		}
	})

	t.Run("selector_local_shadow_of_imported_pkg_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "other/consts.go", `package other

const ExportedClass = 9999
`)
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "shadow_import_caller.go", `package planted

import "example.com/other"

type lockCfg struct {
	ExportedClass int
}

func runShadowImport(db interface{ Exec(string, ...any) }, other lockCfg) {
	withPlantedLock(db, other.ExportedClass, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected locally shadowed imported package selector other.ExportedClass to be marked unresolved")
		}
	})

	t.Run("method_receiver_shadow_of_package_const_rejected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "recv_shadow_caller.go", `package planted

const safeClass = 9999

type lockKey int

func (safeClass lockKey) run(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, safeClass, 1)
}
`)
		_, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) == 0 {
			t.Fatalf("expected method receiver shadowing package const to be marked unresolved")
		}
	})

	t.Run("imported_exported_const_collision_detected", func(t *testing.T) {
		dir := t.TempDir()
		writeFile(t, dir, "other/consts.go", fmt.Sprintf(`package other

const ExportedClass = %d
`, linksfreshnessstore.SlotLockClass))
		writeFile(t, dir, "helper.go", helperSrc)
		writeFile(t, dir, "imported_caller.go", `package planted

import "example.com/other"

func runImported(db interface{ Exec(string, ...any) }) {
	withPlantedLock(db, other.ExportedClass, 1)
}
`)
		classes, unresolved := scanAdvisoryClasses(t, dir, "")
		if len(unresolved) > 0 {
			t.Fatalf("imported exported const unresolved: %v", unresolved)
		}
		hits := l.collisions(t, classes, linksfreshnessstore.SlotLockClass)
		if len(hits) != 1 {
			t.Fatalf("imported exported const collisions = %v, want 1", hits)
		}
	})
}
