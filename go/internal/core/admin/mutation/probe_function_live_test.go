// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #9669 disposable PostgreSQL proof of the function EXECUTE grant kind: a function row probes compatible only as a role holding EXECUTE after PUBLIC loses it; a missing EXECUTE, a table named as a function, and a wrong overload each give exactly their finding; the two content reader manifests probe compatible as their own least-privilege roles; disposable bootstrapped database per test
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
)

// TestSchemaProbeFunctionRowLive runs the probe as least-privilege roles
// against one bootstrapped database with PUBLIC's EXECUTE on the probed
// functions revoked, so only the manifest's own grant can satisfy a
// function row. Stock PostgreSQL grants EXECUTE to PUBLIC, which would
// otherwise mask a missing grant.
func TestSchemaProbeFunctionRowLive(t *testing.T) {
	db := openLiveDatabase(t)
	db.exec(`REVOKE EXECUTE ON FUNCTION public.` + readyFunction + `() FROM PUBLIC`)
	db.exec(`REVOKE EXECUTE ON FUNCTION public.eshu_secret_line_findings(text) FROM PUBLIC`)

	schemaRow := mutation.Grant{Kind: mutation.ObjectSchema, Schema: "public", Privilege: mutation.PrivilegeUsage}
	manifest := []mutation.Grant{schemaRow, functionRow()}
	signature := readyFunction + "()"

	t.Run("compatible", func(t *testing.T) {
		requireFindings(t, db.probeAs(t, probedGrants(manifest), manifest), mutation.SchemaCompatible)
	})
	t.Run("execute missing", func(t *testing.T) {
		requireFindings(t, db.probeAs(t, mutation.SchemaProbeGrants(), manifest), mutation.SchemaIncompatible, mutation.SchemaFinding{
			Kind: mutation.FindingPrivilegeMissing, Schema: "public", Relation: signature, Privilege: mutation.PrivilegeExecute,
		})
	})
	t.Run("a table is not a function", func(t *testing.T) {
		asFunction := functionRow()
		asFunction.Table = ledgerTable
		requireFindings(t, db.probeAs(t, probedGrants(manifest), []mutation.Grant{schemaRow, asFunction}), mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingRelationMissing, Schema: "public", Relation: ledgerTable + "()"})
	})
	t.Run("argument types pin the overload", func(t *testing.T) {
		withArg := []mutation.Grant{schemaRow, {
			Kind: mutation.ObjectFunction, Schema: "public", Table: "eshu_secret_line_findings",
			Privilege: mutation.PrivilegeExecute, Columns: []string{"text"},
		}}
		requireFindings(t, db.probeAs(t, probedGrants(withArg), withArg), mutation.SchemaCompatible)

		noArg := []mutation.Grant{schemaRow, {
			Kind: mutation.ObjectFunction, Schema: "public", Table: "eshu_secret_line_findings",
			Privilege: mutation.PrivilegeExecute,
		}}
		requireFindings(t, db.probeAs(t, probedGrants(withArg), noArg), mutation.SchemaIncompatible,
			mutation.SchemaFinding{Kind: mutation.FindingRelationMissing, Schema: "public", Relation: "eshu_secret_line_findings()"})
	})
	t.Run("content reader manifests", func(t *testing.T) {
		// The substring state case mirrors the v0.7.0 code content read
		// manifest: the readiness gate's EXECUTE row plus its SELECT row.
		substringRead := append(contentReadManifest(), substringStateRow())
		for _, manifest := range [][]mutation.Grant{contentReadManifest(), secretReadManifest(), substringRead} {
			requireFindings(t, db.probeAs(t, probedGrants(manifest), manifest), mutation.SchemaCompatible)
		}
	})
	t.Run("coreserve code reader manifests", func(t *testing.T) {
		db.exec(`REVOKE EXECUTE ON FUNCTION public.eshu_content_substring_indexes_valid() FROM PUBLIC`)
		manifests := coreserveGrantManifests(t)
		for _, name := range []string{"CodeFlowReadGrants", "CodeContentReadGrants"} {
			manifest := manifests[name]
			if len(manifest) == 0 {
				t.Fatalf("coreserve manifest %s not extracted", name)
			}
			requireFindings(t, db.probeAs(t, probedGrants(manifest), manifest), mutation.SchemaCompatible)
		}
	})
}
