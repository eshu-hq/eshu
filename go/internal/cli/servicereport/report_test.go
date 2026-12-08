// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package servicereport

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/serviceintel"
)

// errReader fails every Read with a non-EOF error, standing in for a stdin
// stream that dies part-way through instead of ending cleanly.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

const sampleServiceStoryEnvelope = `{
  "data": {
    "service_identity": {
      "service_id": "svc:checkout",
      "service_name": "checkout",
      "kind": "service",
      "repo_id": "repo:checkout",
      "limitations": ["materialization pending for one lane"]
    },
    "entrypoints": [{"x": 1}],
    "network_paths": [{"y": 1}],
    "deployment_lanes": [{"lane_type": "kubernetes"}],
    "result_limits": {"truncated": false}
  },
  "truth": {
    "level": "exact",
    "basis": "authoritative_graph",
    "freshness": {"state": "fresh"}
  }
}`

const sampleSupplyChainEnvelope = `{
  "data": {
    "count": 3,
    "truncated": false,
    "eol_risks": [
      {
        "status": "eol",
        "cycle": "8",
        "eol_date": "2026-03-31",
        "maintenance_status": "eol",
        "product": "java",
        "vendor": "oracle",
        "reason": "Java 8 reached EOL"
      }
    ]
  },
  "truth": {
    "level": "exact",
    "basis": "authoritative_graph",
    "freshness": {"state": "fresh"}
  }
}`

func TestReadInputFromFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "story.json")
	writeFile(t, path, sampleServiceStoryEnvelope)

	got, err := ReadInput(strings.NewReader(""), path)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != sampleServiceStoryEnvelope {
		t.Fatalf("ReadInput did not return the file contents verbatim")
	}
}

func TestReadInputFromStdin(t *testing.T) {
	got, err := ReadInput(strings.NewReader(sampleServiceStoryEnvelope), "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != sampleServiceStoryEnvelope {
		t.Fatalf("ReadInput did not return stdin contents verbatim")
	}
}

// TestReadInputEmptyStdinErrors pins the empty-stdin message verbatim. The
// check exists for the message, not to stop an empty report from printing:
// empty bytes never reach a report, because ParseServiceStoryResponse cannot
// decode them (TestParseServiceStoryResponseEmptyInputFailsAtDecode shows what
// the operator would get instead). Both halves of that rationale are stated in
// doc.go and README.md, so both are pinned here.
func TestReadInputEmptyStdinErrors(t *testing.T) {
	_, err := ReadInput(strings.NewReader("   "), "")
	if err == nil {
		t.Fatalf("expected an error for empty stdin with no --from path")
	}
	const want = "no service-story response provided; pass --from or pipe JSON on stdin"
	if err.Error() != want {
		t.Fatalf("ReadInput empty-stdin message = %q, want %q", err.Error(), want)
	}
}

// TestParseServiceStoryResponseEmptyInputFailsAtDecode is the other half of
// ReadInput's empty-stdin rationale: whitespace-only input does not fall
// through to a silent empty report, it fails at decode with a message that
// says nothing useful to an operator. That is what ReadInput's check replaces.
func TestParseServiceStoryResponseEmptyInputFailsAtDecode(t *testing.T) {
	for _, input := range []string{"", "   ", "\n\t "} {
		_, _, err := ParseServiceStoryResponse([]byte(input))
		if err == nil {
			t.Fatalf("expected a decode error for %q, got a usable dossier", input)
		}
		const want = "decode service-story response: unexpected end of JSON input"
		if err.Error() != want {
			t.Fatalf("ParseServiceStoryResponse(%q) error = %q, want %q", input, err.Error(), want)
		}
	}
}

// TestReadInputWhitespacePathReadsStdin pins the branch condition in
// ReadInput: strings.TrimSpace decides whether a file is opened, so a
// whitespace-only --from path never touches the filesystem and stdin is read
// instead. This is the trap the package docs call out.
func TestReadInputWhitespacePathReadsStdin(t *testing.T) {
	got, err := ReadInput(strings.NewReader(sampleServiceStoryEnvelope), "   ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(got) != sampleServiceStoryEnvelope {
		t.Fatalf("a whitespace-only path must fall through to stdin, got %q", got)
	}
}

// TestReadInputStdinReadErrorPropagates covers ReadInput's third error return:
// io.ReadAll failing on its own, which is neither the file read failing nor
// stdin arriving empty.
func TestReadInputStdinReadErrorPropagates(t *testing.T) {
	sentinel := errors.New("stdin stream broke")
	_, err := ReadInput(errReader{err: sentinel}, "")
	if err == nil {
		t.Fatalf("expected an error when the stdin reader itself fails")
	}
	if !errors.Is(err, sentinel) {
		t.Fatalf("ReadInput must wrap the underlying stdin read error, got %v", err)
	}
	if !strings.Contains(err.Error(), "read service-story response from stdin") {
		t.Fatalf("expected the stdin-read message, got %v", err)
	}
}

func TestReadInputMissingFileErrors(t *testing.T) {
	if _, err := ReadInput(strings.NewReader(""), filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatalf("expected an error for a nonexistent --from path")
	}
}

func TestParseServiceStoryResponseEnvelope(t *testing.T) {
	dossier, truth, err := ParseServiceStoryResponse([]byte(sampleServiceStoryEnvelope))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truth == nil {
		t.Fatalf("expected a non-nil truth envelope from the wrapped response")
	}
	identity, _ := dossier["service_identity"].(map[string]any)
	if identity["service_name"] != "checkout" {
		t.Fatalf("dossier missing expected service_identity.service_name: %+v", dossier)
	}
}

func TestParseServiceStoryResponseBareDossier(t *testing.T) {
	bare := `{"service_identity": {"service_id": "svc:x", "service_name": "x"}}`
	dossier, truth, err := ParseServiceStoryResponse([]byte(bare))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if truth != nil {
		t.Fatalf("a bare dossier has no truth envelope, got %+v", truth)
	}
	identity, _ := dossier["service_identity"].(map[string]any)
	if identity["service_name"] != "x" {
		t.Fatalf("dossier missing expected service_identity.service_name: %+v", dossier)
	}
}

func TestParseServiceStoryResponseInvalidJSON(t *testing.T) {
	if _, _, err := ParseServiceStoryResponse([]byte("{not json")); err == nil {
		t.Fatalf("expected an error for invalid JSON")
	}
}

func TestSupplyChainSectionNoPathReturnsNil(t *testing.T) {
	section, err := SupplyChainSection("", serviceintel.ReportSubject{ServiceName: "checkout"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if section != nil {
		t.Fatalf("expected a nil section when no path is given, got %+v", section)
	}
}

func TestSupplyChainSectionReadsCapturedInventory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supply-chain.json")
	writeFile(t, path, sampleSupplyChainEnvelope)

	section, err := SupplyChainSection(path, serviceintel.ReportSubject{ServiceName: "checkout"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if section == nil {
		t.Fatalf("expected a non-nil section for a captured supply-chain inventory")
	}
	if section.Kind != serviceintel.SectionSupplyChain {
		t.Fatalf("section.Kind = %q, want %q", section.Kind, serviceintel.SectionSupplyChain)
	}
}

func TestSupplyChainSectionMissingFileErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.json")
	if _, err := SupplyChainSection(path, serviceintel.ReportSubject{ServiceName: "checkout"}); err == nil {
		t.Fatalf("expected an error for a nonexistent --supply-chain-from path")
	}
}

func TestRenderReportRendersComposedReport(t *testing.T) {
	dossier, truth, err := ParseServiceStoryResponse([]byte(sampleServiceStoryEnvelope))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	input := serviceintel.FromServiceStory(dossier, truth)
	report := serviceintel.Compose(input)

	var out bytes.Buffer
	RenderReport(&out, report)
	rendered := out.String()

	for _, want := range []string{"checkout", "Service identity", "Supply-chain evidence", "[UNSUPPORTED]", "Suggested investigations:", "unsupported_lane"} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("rendered report missing %q:\n%s", want, rendered)
		}
	}
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatalf("write test fixture %s: %v", path, err)
	}
}

// TestParseServiceStoryResponseNullDataTakesBarePath pins the doc claim that an
// explicit "data": null falls through to the bare-dossier path.
//
// TestParseServiceStoryResponseBareDossier covers the *absent* data key, which
// is a different input: absent and explicit-null both leave envelope.Data nil,
// but only a test that sends the null proves the doc's "alike" claim. Without
// this, changing the guard to check for the key's presence would keep every
// other test green and silently contradict the comment.
func TestParseServiceStoryResponseNullDataTakesBarePath(t *testing.T) {
	t.Parallel()

	dossier, truth, err := ParseServiceStoryResponse([]byte(`{"data": null, "service": "checkout"}`))
	if err != nil {
		t.Fatalf("ParseServiceStoryResponse() error = %v, want nil", err)
	}
	if truth != nil {
		t.Errorf("truth = %+v, want nil on the bare path", truth)
	}
	// The bare path re-decodes the whole object, so the sibling key survives
	// and the "data" key is present with a nil value.
	if got := dossier["service"]; got != "checkout" {
		t.Errorf("dossier[\"service\"] = %v, want \"checkout\" -- the bare path should re-decode the whole object", got)
	}
	if _, ok := dossier["data"]; !ok {
		t.Errorf("dossier is missing the \"data\" key; got %v -- the bare path decodes the raw object, envelope fields included", dossier)
	}
}

// TestSupplyChainSectionWhitespacePathReturnsNil pins the doc claim that a
// whitespace-only --supply-chain-from is treated as absent, mirroring
// ReadInput's strings.TrimSpace branch.
//
// TestSupplyChainSectionNoPathReturnsNil only exercises "". A guard weakened to
// `path == ""` would keep that test green and start trying to read a file named
// "   ", surfacing a confusing read error instead of the documented nil section.
func TestSupplyChainSectionWhitespacePathReturnsNil(t *testing.T) {
	t.Parallel()

	for _, path := range []string{" ", "   ", "\t", "\n", " \t\n "} {
		section, err := SupplyChainSection(path, serviceintel.ReportSubject{ServiceName: "checkout"})
		if err != nil {
			t.Errorf("SupplyChainSection(%q) error = %v, want nil", path, err)
		}
		if section != nil {
			t.Errorf("SupplyChainSection(%q) = %+v, want nil -- whitespace is treated as absent", path, section)
		}
	}
}
