// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reportbundle

import (
	"strings"
	"testing"

	querycontract "github.com/eshu-hq/eshu/go/internal/apicontract"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestValidate_PublicProfileWithPayloadsIsRejected is the redaction-safety
// regression that matters most: a bundle can claim redaction.profile ==
// public yet still carry a non-nil Payloads section (raw excerpts / fact
// payload bytes). Validate MUST reject that inconsistency instead of silently
// stripping Payloads before the share-safe walk and passing — otherwise a
// maintainer's `eshu report validate --require-public` gate green-lights a
// bundle that leaks private payload bytes. Payloads are legitimate ONLY under
// the private-triage profile.
func TestValidate_PublicProfileWithPayloadsIsRejected(t *testing.T) {
	t.Parallel()

	tamperedPublic := func(t *testing.T) Bundle {
		t.Helper()
		bundle := minimalPublicBundle(t)
		// Profile stays public, but a payload attachment is smuggled in.
		bundle.Payloads = &PayloadAttachment{
			Warning: payloadAttachmentWarning,
			Excerpts: []CitationExcerpt{
				{
					CitationRef: CitationRef{Kind: "file", RepoID: "demo/service", RelativePath: "main.go"},
					Excerpt:     "func Handler() { secretValue }",
				},
			},
			Facts: []facts.Envelope{
				{FactID: "f1", FactKind: "repository", StableFactKey: "repo:demo/service", ScopeID: "s1", GenerationID: "g1", Payload: map[string]any{"description": "leaked"}},
			},
		}
		return bundle
	}

	tests := []struct {
		name string
		opts ValidateOptions
	}{
		{name: "require-public rejects public+payloads", opts: ValidateOptions{RequirePublic: true}},
		{name: "default validate also rejects public+payloads", opts: ValidateOptions{}},
	}
	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			bundle := tamperedPublic(t)
			err := Validate(bundle, tt.opts)
			if err == nil {
				t.Fatalf("Validate(public profile + non-nil Payloads, %+v) error = nil, want rejection", tt.opts)
			}
			if !strings.Contains(err.Error(), "payload") {
				t.Fatalf("Validate() error = %q, want a payload-inconsistency message", err.Error())
			}
		})
	}
}

// TestValidate_PrivateTriageWithPayloadsPasses proves the legitimate case
// still works: a private-triage bundle that carries a Payloads attachment
// passes default Validate (the payload section is excluded from the share-safe
// walk, the rest of the bundle is still checked), but fails --require-public.
func TestValidate_PrivateTriageWithPayloadsPasses(t *testing.T) {
	t.Parallel()

	bundle, err := Capture(CaptureInput{
		Surface:         "api",
		Target:          "/api/v0/services/checkout/story",
		IncludePayloads: true,
		PayloadExcerpts: []CitationExcerpt{
			{CitationRef: CitationRef{Kind: "file", RepoID: "demo/service", RelativePath: "main.go"}, Excerpt: "raw excerpt"},
		},
	})
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}
	if bundle.Redaction.Profile != ProfilePrivateTriage || bundle.Payloads == nil {
		t.Fatalf("expected a private-triage bundle with a payload attachment, got profile=%q payloads=%v", bundle.Redaction.Profile, bundle.Payloads)
	}
	if err := Validate(bundle, ValidateOptions{}); err != nil {
		t.Fatalf("Validate(private-triage bundle) error = %v, want nil", err)
	}
	if err := Validate(bundle, ValidateOptions{RequirePublic: true}); err == nil {
		t.Fatalf("Validate(private-triage bundle, RequirePublic) error = nil, want rejection")
	}
}

// TestValidate_PrivateTriageWithoutPayloadsIsRejected guards the inverse
// inconsistency: a bundle labeled private-triage but carrying no Payloads
// attachment is malformed (the profile only exists to carry payloads), and
// Validate rejects it rather than accept a mislabeled artifact.
func TestValidate_PrivateTriageWithoutPayloadsIsRejected(t *testing.T) {
	t.Parallel()

	bundle := minimalPublicBundle(t)
	bundle.Redaction.Profile = ProfilePrivateTriage
	bundle.Payloads = nil

	if err := Validate(bundle, ValidateOptions{}); err == nil {
		t.Fatalf("Validate(private-triage profile + nil Payloads) error = nil, want rejection")
	}
}

// TestValidate_SensitiveTargetQueryStringIsRejected is the Validate-side half
// of the target-query-string leak. Capture now splits the query string off, but
// a maintainer runs `eshu report validate --require-public` against a file
// somebody sent them — possibly hand-edited, possibly written by an older
// binary. Validate has to catch the leak on its own rather than trust that
// Capture produced the bundle.
func TestValidate_SensitiveTargetQueryStringIsRejected(t *testing.T) {
	t.Parallel()

	bundle := minimalPublicBundle(t)
	bundle.Query.Target = targetWithSensitiveQueryString()

	for _, opts := range []ValidateOptions{{}, {RequirePublic: true}} {
		err := Validate(bundle, opts)
		if err == nil {
			t.Fatalf("Validate(target with a sensitive query string, %+v) error = nil, want rejection", opts)
		}
		if !strings.Contains(err.Error(), "api_key") {
			t.Errorf("Validate() error = %q, want it to name the offending \"api_key\" parameter", err.Error())
		}
	}
}

// TestValidate_UnparseableTargetQueryStringIsRejected is the maintainer-side
// half of the same case Capture refuses. `--require-public` is run against
// bundles other people send you, so it cannot lean on Capture having produced
// the file: a bundle whose target query string net/url cannot parse may carry a
// credential nobody could redact key by key, and is rejected rather than read
// as "no sensitive parameters found".
func TestValidate_UnparseableTargetQueryStringIsRejected(t *testing.T) {
	t.Parallel()

	bundle := minimalPublicBundle(t)
	bundle.Query.Target = targetWithUnparseableQueryString()

	for _, opts := range []ValidateOptions{{}, {RequirePublic: true}} {
		err := Validate(bundle, opts)
		if err == nil {
			t.Fatalf("Validate(unparseable target query string, %+v) error = nil, want rejection", opts)
		}
		if !strings.Contains(err.Error(), "query.target") {
			t.Errorf("Validate() error = %q, want it to name query.target", err.Error())
		}
	}
}

// TestValidate_NestedCredentialInTargetParamValueIsRejected covers the leak
// that survives inside a benign-named parameter's VALUE. Capture drops the
// parameter, but a hand-edited bundle or one written before this check existed
// still carries it in query.target, so Validate has to find it on its own.
func TestValidate_NestedCredentialInTargetParamValueIsRejected(t *testing.T) {
	t.Parallel()

	bundle := minimalPublicBundle(t)
	bundle.Query.Target = targetWithNestedCredentialValue()

	for _, opts := range []ValidateOptions{{}, {RequirePublic: true}} {
		err := Validate(bundle, opts)
		if err == nil {
			t.Fatalf("Validate(target parameter value embedding a sensitive key, %+v) error = nil, want rejection", opts)
		}
		if !strings.Contains(err.Error(), "next") {
			t.Errorf("Validate() error = %q, want it to name the offending %q parameter", err.Error(), "next")
		}
	}
}

// TestValidate_EmbeddedCredentialPathNamesTheListElement pins the location
// Validate reports for a list-valued parameter. A maintainer given
// "query.params.filters.redirect" has to open the bundle and read every element
// of that list to find the one that tripped the check; the index is what makes
// the message actionable, and the path builder already formats indices for a
// list of objects. It stopped at the parent only when the list held plain
// strings — the one shape a reporter's repeated parameter actually takes.
func TestValidate_EmbeddedCredentialPathNamesTheListElement(t *testing.T) {
	t.Parallel()

	bundle := minimalPublicBundle(t)
	bundle.Query.Params = map[string]any{
		"filters": map[string]any{
			"redirect": []any{
				"/api/v0/x?page=2",
				"/api/v0/x?api_key=sk-live-placeholder",
			},
		},
	}

	err := Validate(bundle, ValidateOptions{})
	if err == nil {
		t.Fatalf("Validate(list element embedding a sensitive key) error = nil, want rejection")
	}
	const want = "query.params.filters.redirect[1]"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("Validate() error = %q, want it to name %q", err.Error(), want)
	}
}

// A target query string with no sensitive parameter is not a leak, so Validate
// accepts it. Rejecting every "?" would fail bundles that carry nothing secret,
// and the redaction contract this package enforces everywhere else is
// key-name-based.
func TestValidate_BenignTargetQueryStringPasses(t *testing.T) {
	t.Parallel()

	targets := []string{
		"/api/v0/services/checkout/story?repo=demo%2Fservice",
		// A nested URL is not by itself a credential. The embedded-pair rule
		// only fires on a sensitive KEY name, so this must still pass.
		"/api/v0/services/checkout/story?next=/api/v0/x?page=2",
	}
	for _, target := range targets {
		bundle := minimalPublicBundle(t)
		bundle.Query.Target = target

		if err := Validate(bundle, ValidateOptions{RequirePublic: true}); err != nil {
			t.Errorf("Validate(benign target query string %q) error = %v, want nil", target, err)
		}
	}
}

// TestValidationChecksMatchValidateBehavior guards the P2 from the #5060 review:
// Bundle.Validation.Checks must not drift from Validate's actual checks. It
// asserts Capture records exactly ValidationChecks, that a bundle satisfying
// every listed check passes Validate (each listed name maps to a real gate,
// not a no-op), and that each listed check rejects when its precondition is
// violated. The len(cases)==len(ValidationChecks) guard forces a new entry to
// arrive with its own rejection case; it cannot prove the absence of an
// unlisted always-run check, so adding a check to Validate still requires
// adding its name here by hand (the doc contract on ValidationChecks).
func TestValidationChecksMatchValidateBehavior(t *testing.T) {
	valid := minimalPublicBundle(t)

	if len(valid.Validation.Checks) != len(ValidationChecks) {
		t.Fatalf("Capture recorded %d checks, want %d (ValidationChecks)", len(valid.Validation.Checks), len(ValidationChecks))
	}
	for i, name := range ValidationChecks {
		if valid.Validation.Checks[i] != name {
			t.Fatalf("Capture recorded Checks[%d]=%q, want %q from ValidationChecks", i, valid.Validation.Checks[i], name)
		}
	}
	if err := Validate(valid, ValidateOptions{}); err != nil {
		t.Fatalf("valid bundle failed Validate: %v (an always-run check may be missing from ValidationChecks)", err)
	}

	cases := []struct {
		check  string
		mutate func(*Bundle)
	}{
		{"schema_version", func(b *Bundle) { b.SchemaVersion = "report/vX" }},
		{"bundle_id", func(b *Bundle) { b.BundleID = "" }},
		{"profile_payloads_consistency", func(b *Bundle) { b.Payloads = &PayloadAttachment{Warning: "x"} }},
		// query_inputs replaced the narrower target_query_string check. The
		// mutation is a Query.Params value rather than a target query string
		// on purpose: params are the half the old check could not see, so a
		// target-only mutation here would still pass against the old code and
		// prove nothing about the widening. The target half stays covered by
		// TestValidateFullEgressCanary.
		{"query_inputs", func(b *Bundle) {
			b.Query.Params = map[string]any{"next": "/api/v0/x?api_key=" + egressExplicitParamSentinel}
		}},
		// The note mutation uses the header form, which no other check in this
		// file exercises: the key=value half would also be caught by a scan that
		// only reused the query-input pair splitter, so a header-shaped pair is
		// what proves the free-text scan is really running.
		{"reporter_note", func(b *Bundle) {
			b.ReporterNote = "curl -H 'Authorization: Bearer " + egressNoteHeaderSentinel + "'"
		}},
		// The error-text mutation plants the credential in Message only, with
		// Details left clean: a mutation that set both would still be rejected by
		// query_inputs (which runs first) and would prove nothing about this
		// check running at all.
		{"response_error_text", func(b *Bundle) {
			b.Response.Error = &querycontract.ErrorEnvelope{
				Code:    "ambiguous",
				Message: composedAmbiguousMessage("checkout?token=" + egressErrorMessageSentinel),
			}
		}},
		{"share_safe_keys", func(b *Bundle) { b.Query.Params = map[string]any{"api_key": "leak"} }},
	}
	for _, tc := range cases {
		found := false
		for _, n := range ValidationChecks {
			if n == tc.check {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("check %q is exercised here but absent from ValidationChecks", tc.check)
		}
		b := minimalPublicBundle(t)
		tc.mutate(&b)
		if err := Validate(b, ValidateOptions{}); err == nil {
			t.Fatalf("Validate accepted a bundle violating %q, want rejection", tc.check)
		}
	}

	if len(ValidationChecks) != len(cases) {
		t.Fatalf("ValidationChecks has %d entries but %d are behavior-guarded here — add the new check's rejection case when extending Validate", len(ValidationChecks), len(cases))
	}
}
