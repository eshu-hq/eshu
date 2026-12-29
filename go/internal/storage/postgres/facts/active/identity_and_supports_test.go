// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

func TestSupportFilterAndCursorParsing(t *testing.T) {
	t.Parallel()

	empty := ContainerImageIdentitySupportFactFilter{}
	if !empty.Empty() {
		t.Fatal("zero filter should be empty")
	}
	for name, f := range map[string]ContainerImageIdentitySupportFactFilter{
		"digests":   {Digests: []string{"sha256:a"}},
		"refs":      {ImageRefs: []string{"img:1"}},
		"repos":     {RepositoryIDs: []string{"r1"}},
		"src repos": {SourceRepositoryIDs: []string{"r2"}},
		"scopes":    {ScopeIDs: []string{"s1"}},
	} {
		if f.Empty() {
			t.Fatalf("%s: expected non-empty", name)
		}
	}
	norm := ContainerImageIdentitySupportFactFilter{
		Digests:             []string{" b ", "a", "a", ""},
		ImageRefs:           []string{" r2 ", "r1"},
		RepositoryIDs:       []string{" repo-b ", "repo-a"},
		SourceRepositoryIDs: []string{" src-b ", "src-a"},
		ScopeIDs:            []string{" s2 ", "s1"},
	}
	norm.Normalize()
	if len(norm.Digests) != 2 || norm.Digests[0] != "a" || norm.ImageRefs[0] != "r1" ||
		norm.RepositoryIDs[0] != "repo-a" || norm.SourceRepositoryIDs[0] != "src-a" || norm.ScopeIDs[0] != "s1" {
		t.Fatalf("Normalize() = %+v", norm)
	}

	valid := supportFactID("scope-a", "sha256:1", 1)
	c1, err := ParseContainerImageIdentitySupportCursor(valid)
	if err != nil {
		t.Fatalf("ParseContainerImageIdentitySupportCursor(valid) error = %v", err)
	}
	c2, _ := ParseContainerImageIdentitySupportCursor(supportFactID("scope-a", "sha256:1", 2))
	c3, _ := ParseContainerImageIdentitySupportCursor(supportFactID("scope-a", "sha256:2", 1))
	c4, _ := ParseContainerImageIdentitySupportCursor(supportFactID("scope-b", "sha256:1", 1))
	if CompareContainerImageIdentitySupportCursors(c1, c1) != 0 {
		t.Fatal("equal cursors should compare 0")
	}
	if CompareContainerImageIdentitySupportCursors(c1, c2) >= 0 ||
		CompareContainerImageIdentitySupportCursors(c2, c3) >= 0 ||
		CompareContainerImageIdentitySupportCursors(c3, c4) >= 0 {
		t.Fatal("cursors must order strictly by (scopeID, digest, supportID)")
	}

	validHex32 := strings.Repeat("aa", 32)
	invalidUTF8 := hex.EncodeToString([]byte{0xff, 0xfe})
	for name, bad := range map[string]string{
		"missing prefix":      "other:61:62:" + validHex32,
		"too few parts":       ContainerImageIdentitySupportFactIDPrefix + "61:62",
		"too many parts":      ContainerImageIdentitySupportFactIDPrefix + "61:62:" + validHex32 + ":00",
		"bad scope hex":       ContainerImageIdentitySupportFactIDPrefix + "zz:62:" + validHex32,
		"empty scope":         ContainerImageIdentitySupportFactIDPrefix + ":62:" + validHex32,
		"invalid utf8 scope":  ContainerImageIdentitySupportFactIDPrefix + invalidUTF8 + ":62:" + validHex32,
		"bad digest hex":      ContainerImageIdentitySupportFactIDPrefix + "61:zz:" + validHex32,
		"empty digest":        ContainerImageIdentitySupportFactIDPrefix + "61::" + validHex32,
		"invalid utf8 digest": ContainerImageIdentitySupportFactIDPrefix + "61:" + invalidUTF8 + ":" + validHex32,
		"bad support hex":     ContainerImageIdentitySupportFactIDPrefix + "61:62:zz",
		"short support":       ContainerImageIdentitySupportFactIDPrefix + "61:62:aabb",
	} {
		if _, err := ParseContainerImageIdentitySupportCursor(bad); err == nil {
			t.Fatalf("%s: expected parse error for %q", name, bad)
		}
	}
}

func TestCICDRunCorrelationAndSupportStreams(t *testing.T) {
	t.Parallel()

	if _, err := ListActiveCICDRunCorrelationFacts(context.Background(), Env{}, []string{"sha256:1"}, nil); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListActiveCICDRunCorrelationFacts(context.Background(), Env{DB: qEmpty}, nil, nil); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("empty filter = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fullPage := make([][]any, pgshared.ListFactsByKindPageSize)
	for i := range fullPage {
		scope := "scope-a"
		digest := "sha256:" + string(rune('a'+i/250)) + hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
		fullPage[i] = factRow(supportFactID(scope, digest, byte(i%250)), "reducer_container_image_identity", ts, `{}`)
	}
	tailID := supportFactID("scope-z", "sha256:z", 1)
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: fullPage},
			{Data: [][]any{factRow(tailID, "reducer_container_image_identity", ts, `{}`)}},
		},
	}
	got, err := ListActiveCICDRunCorrelationFacts(context.Background(), Env{DB: q}, []string{"sha256:1"}, []string{"img:1"})
	if err != nil || len(got) != pgshared.ListFactsByKindPageSize+1 {
		t.Fatalf("multi-page support = (%d, %v)", len(got), err)
	}
	if q.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("BeginReadOnlyRepeatableReadCalls = %d, want 1", q.BeginReadOnlyRepeatableReadCalls)
	}

	// Invalid fact ID and non-advancing cursor fail closed.
	qBadID := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{factRow("not-a-support-id", "reducer_container_image_identity", ts, `{}`)}}},
	}
	if _, err := ListCurrentContainerImageIdentitySupportFacts(context.Background(), Env{DB: qBadID}, ContainerImageIdentitySupportFactFilter{Digests: []string{"sha256:1"}}); err == nil || errors.Unwrap(err) == nil {
		t.Fatalf("expected wrapped invalid fact ID error, got %v", err)
	}

	idSame := supportFactID("scope-a", "sha256:1", 1)
	qNonAdvancing := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{Data: [][]any{
			factRow(idSame, "reducer_container_image_identity", ts, `{}`),
			factRow(idSame, "reducer_container_image_identity", ts, `{}`),
		}}},
	}
	if _, err := ListCurrentContainerImageIdentitySupportFactsFrom(context.Background(), qNonAdvancing, ContainerImageIdentitySupportFactFilter{Digests: []string{"sha256:1"}}); err == nil {
		t.Fatal("expected non-advancing cursor error")
	}

	wantErr := errors.New("support fail")
	for name, tc := range map[string]struct {
		resp       fake.Rows
		checkCause bool
	}{
		"query err": {resp: fake.Rows{FailWith: wantErr}, checkCause: true},
		"scan err":  {resp: fake.Rows{Data: [][]any{{"bad"}}}},
		"rows err":  {resp: fake.Rows{Data: [][]any{factRow(idSame, "reducer_container_image_identity", ts, `{}`)}, IterErr: wantErr}, checkCause: true},
	} {
		fq := &fake.ExecQueryer{QueryResponses: []fake.Rows{tc.resp}}
		_, err := ListCurrentContainerImageIdentitySupportFactsFrom(context.Background(), fq, ContainerImageIdentitySupportFactFilter{Digests: []string{"sha256:1"}})
		if err == nil || errors.Unwrap(err) == nil {
			t.Fatalf("%s: expected wrapped error, got %v", name, err)
		}
		if tc.checkCause && !errors.Is(err, wantErr) {
			t.Fatalf("%s: expected errors.Is(err, wantErr), got %v", name, err)
		}
	}

	// CombineDistinctFactStreams
	combined, err := CombineDistinctFactStreams([]facts.Envelope{{FactID: "a"}}, []facts.Envelope{{FactID: "b"}})
	if err != nil || len(combined) != 2 || combined[0].FactID != "a" || combined[1].FactID != "b" {
		t.Fatalf("CombineDistinctFactStreams = (%v, %v)", combined, err)
	}
	if _, err := CombineDistinctFactStreams([]facts.Envelope{{FactID: ""}}); err == nil {
		t.Fatal("expected empty fact ID error")
	}
	if _, err := CombineDistinctFactStreams([]facts.Envelope{{FactID: "a"}}, []facts.Envelope{{FactID: "a"}}); err == nil {
		t.Fatal("expected duplicate fact ID error")
	}
}

func TestListActiveSBOMAttestationAttachmentFacts(t *testing.T) {
	t.Parallel()

	if _, err := ListActiveSBOMAttestationAttachmentFacts(context.Background(), Env{}, []string{"sha256:1"}); err == nil {
		t.Fatal("expected nil DB error")
	}
	qEmpty := &fake.ExecQueryer{}
	if got, err := ListActiveSBOMAttestationAttachmentFacts(context.Background(), Env{DB: qEmpty}, []string{" ", ""}); err != nil || got != nil || len(qEmpty.Queries) != 0 {
		t.Fatalf("empty digests = (%v, %v, queries=%d)", got, err, len(qEmpty.Queries))
	}

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	legacyFull := makeFactRows("sbom", "sbom.document", pgshared.ListFactsByKindPageSize, ts)
	legacyTail := [][]any{factRow("sbom-tail", "sbom.document", ts.Add(time.Hour), `{}`)}
	supID := supportFactID("scope-a", "sha256:1", 1)
	q := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: legacyFull},
			{Data: legacyTail},
			{Data: [][]any{factRow(supID, "reducer_container_image_identity", ts, `{}`)}},
		},
	}
	got, err := ListActiveSBOMAttestationAttachmentFacts(context.Background(), Env{DB: q, StaticSnapshot: true}, []string{"sha256:1"})
	if err != nil || len(got) != pgshared.ListFactsByKindPageSize+2 {
		t.Fatalf("SBOM multi-page = (%d, %v)", len(got), err)
	}
	if !strings.Contains(q.Queries[0].Query, "image://derived/%") {
		t.Fatalf("expected StaticSnapshot exclusion in SBOM query")
	}
	if q.Queries[1].Args[1] == "" {
		t.Fatalf("expected second page cursor to advance, got %#v", q.Queries[1].Args)
	}

	// Duplicate ID between legacy and support stream fails closed.
	qDup := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow(supID, "sbom.document", ts, `{}`)}},
			{Data: [][]any{factRow(supID, "reducer_container_image_identity", ts, `{}`)}},
		},
	}
	if _, err := ListActiveSBOMAttestationAttachmentFacts(context.Background(), Env{DB: qDup}, []string{"sha256:1"}); err == nil {
		t.Fatal("expected duplicate fact ID error")
	}

	for name, responses := range map[string][]fake.Rows{
		"legacy query err":  {{FailWith: errors.New("e1")}},
		"legacy scan err":   {{Data: [][]any{{"bad"}}}},
		"legacy rows err":   {{Data: legacyTail, IterErr: errors.New("e1")}},
		"support query err": {{Data: legacyTail}, {FailWith: errors.New("e2")}},
	} {
		fq := &fake.ExecQueryer{QueryResponses: responses}
		if _, err := ListActiveSBOMAttestationAttachmentFacts(context.Background(), Env{DB: fq}, []string{"sha256:1"}); err == nil {
			t.Fatalf("SBOM %s: expected error", name)
		}
	}
}

func TestIdentityWarningsAndKubernetesOCILoaders(t *testing.T) {
	t.Parallel()

	ts := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	// LoadIdentityFactsUncached: nil DB, direct, snapshot (repeatable read), LSN standby, StaticSnapshot bypasses LSN.
	if _, err := LoadIdentityFactsUncached(context.Background(), Env{}, false); err == nil {
		t.Fatal("expected nil DB error")
	}
	qDirect := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{factRow("id-1", "oci_registry.image_manifest", ts, `{}`)}}}}
	got, err := LoadIdentityFactsUncached(context.Background(), Env{DB: qDirect}, false)
	if err != nil || len(got) != 1 || qDirect.BeginReadOnlyRepeatableReadCalls != 0 {
		t.Fatalf("direct identity = (%d, %v, tx=%d)", len(got), err, qDirect.BeginReadOnlyRepeatableReadCalls)
	}

	qSnap := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{factRow("id-2", "oci_registry.image_manifest", ts, `{}`)}}}}
	got, err = LoadIdentityFactsUncached(context.Background(), Env{DB: qSnap}, true)
	if err != nil || len(got) != 1 || qSnap.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("snapshot identity = (%d, %v, tx=%d)", len(got), err, qSnap.BeginReadOnlyRepeatableReadCalls)
	}

	qPrimary := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/123456", Valid: true}}}}}}
	qStandby := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{factRow("id-lsn", "oci_registry.image_manifest", ts, `{}`)}}}}
	lsn := &fakeLSNReader{queryer: qStandby}
	got, err = LoadIdentityFactsUncached(context.Background(), Env{DB: qPrimary, LSN: lsn}, true)
	if err != nil || len(got) != 1 || got[0].FactID != "id-lsn" || lsn.calls != 1 || lsn.lastLSN != "0/123456" {
		t.Fatalf("LSN identity = (%v, %v, calls=%d, lsn=%q)", got, err, lsn.calls, lsn.lastLSN)
	}

	qSnapErr := &fake.ExecQueryer{QueryResponses: []fake.Rows{{FailWith: errors.New("boom")}}}
	if _, err := LoadIdentityFactsUncached(context.Background(), Env{DB: qSnapErr}, true); err == nil {
		t.Fatal("expected snapshot identity error")
	}

	// ListActiveContainerImageIdentityWarnings
	if _, err := ListActiveContainerImageIdentityWarnings(context.Background(), Env{}); err == nil {
		t.Fatal("expected nil DB error for warnings")
	}
	qWarn := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{factRow("w-1", "oci_registry.warning", ts, `{}`)}}}}
	got, err = ListActiveContainerImageIdentityWarnings(context.Background(), Env{DB: qWarn})
	if err != nil || len(got) != 1 || got[0].FactID != "w-1" {
		t.Fatalf("warnings = (%v, %v)", got, err)
	}

	// SQL invariant for Kubernetes OCI narrowed queries.
	if !strings.Contains(IdentityFactFilterSQL, KubernetesCorrelationOCIFactFilterSQL) {
		t.Fatal("KubernetesCorrelationOCIFactFilterSQL must be a verbatim substring of IdentityFactFilterSQL")
	}
	if strings.Contains(ListActiveKubernetesCorrelationOCISourceFactsQuery, "aws_image_reference") ||
		strings.Contains(ProbeKubernetesCorrelationOCIEpochQuery, "aws_image_reference") {
		t.Fatal("Kubernetes OCI queries must narrow away non-OCI arms")
	}

	// ListActiveKubernetesCorrelationOCISourceFacts
	if _, _, err := ListActiveKubernetesCorrelationOCISourceFacts(context.Background(), Env{}, false); err == nil {
		t.Fatal("expected nil DB error for k8s OCI source facts")
	}
	qK8sDirect := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("oci-1", "oci_registry.image_manifest", ts, `{}`)}},
			{Data: [][]any{{int64(1), sql.NullTime{Time: ts, Valid: true}, "fp-1"}}},
		},
	}
	got, epoch, err := ListActiveKubernetesCorrelationOCISourceFacts(context.Background(), Env{DB: qK8sDirect}, false)
	if err != nil || len(got) != 1 || epoch.EpochCount != 1 || epoch.EpochFingerprint != "fp-1" || epoch.EpochMaxObservedAt == nil || !epoch.EpochMaxObservedAt.Equal(ts) {
		t.Fatalf("k8s direct = (%d, %+v, %v)", len(got), epoch, err)
	}

	qK8sSnap := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: nil},
			{Data: [][]any{{int64(0), sql.NullTime{Valid: false}, ""}}},
		},
	}
	got, epoch, err = ListActiveKubernetesCorrelationOCISourceFacts(context.Background(), Env{DB: qK8sSnap}, true)
	if err != nil || len(got) != 0 || epoch.EpochCount != 0 || epoch.EpochMaxObservedAt != nil || qK8sSnap.BeginReadOnlyRepeatableReadCalls != 1 {
		t.Fatalf("k8s snap empty = (%d, %+v, %v, tx=%d)", len(got), epoch, err, qK8sSnap.BeginReadOnlyRepeatableReadCalls)
	}

	qK8sPrimary := &fake.ExecQueryer{QueryResponses: []fake.Rows{{Data: [][]any{{sql.NullString{String: "0/ABCDEF", Valid: true}}}}}}
	qK8sStandby := &fake.ExecQueryer{
		QueryResponses: []fake.Rows{
			{Data: [][]any{factRow("oci-lsn", "oci_registry.image_index", ts, `{}`)}},
			{Data: [][]any{{int64(1), sql.NullTime{Time: ts, Valid: true}, "fp-lsn"}}},
		},
	}
	k8sLSN := &fakeLSNReader{queryer: qK8sStandby}
	got, epoch, err = ListActiveKubernetesCorrelationOCISourceFacts(context.Background(), Env{DB: qK8sPrimary, LSN: k8sLSN}, true)
	if err != nil || len(got) != 1 || epoch.EpochFingerprint != "fp-lsn" || k8sLSN.calls != 1 || k8sLSN.lastLSN != "0/ABCDEF" {
		t.Fatalf("k8s LSN = (%d, %+v, %v, calls=%d)", len(got), epoch, err, k8sLSN.calls)
	}

	for name, responses := range map[string][]fake.Rows{
		"stream err": {{FailWith: errors.New("stream")}},
		"probe err":  {{Data: nil}, {FailWith: errors.New("probe")}},
	} {
		fq := &fake.ExecQueryer{QueryResponses: responses}
		if _, _, err := ListActiveKubernetesCorrelationOCISourceFacts(context.Background(), Env{DB: fq}, false); err == nil {
			t.Fatalf("k8s %s: expected error", name)
		}
	}
}
