// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// collectorSDKProtocolV1Alpha3 is the paged collector extension wire
// contract. It mirrors collector.ProtocolVersionV1Alpha3 in the
// sdk/go/collector module: the host decodes the page envelope at the JSON
// level into its own ResultPage, which shadows the Result.Page field the
// pinned eshu-sdk/collector module carries since v0.2.0-rc.3. The string
// values must stay identical; TestPagedDecodeAcceptsLegacyAndPaged pins the
// mirror against the SDK module's own paged fixture.
const collectorSDKProtocolV1Alpha3 = "collector-sdk/v1alpha3"

// DefaultMaxResultPages bounds how many satellite calls one claim may
// reassemble. A hostile 93 MB result needs about 24 pages at the 4 MiB
// stdout bound, so 64 leaves headroom while keeping a runaway satellite from
// holding a claim past its deadline one page at a time. The bound is
// explicit and documented (never a silent fact ceiling): facts that do not
// fit one page move to the next, and breaching the page bound fails the claim
// terminal naming the bound, with the satellite's cursor protocol left intact
// so a narrower page bound resumes cleanly on retry.
const DefaultMaxResultPages = 64

// ResultPage is the host-side mirror of the collector-sdk/v1alpha3 page
// continuation (collector.ResultPage in sdk/go/collector). JSON tags must
// stay field-for-field identical with the SDK type; the cross-module fixture
// test pins them.
type ResultPage struct {
	// Cursor is the opaque satellite-minted resume token, required while
	// More is true and empty on the final page.
	Cursor string `json:"cursor,omitempty"`
	// More reports whether the host must re-invoke the satellite with
	// Cursor to fetch the next page.
	More bool `json:"more,omitempty"`
	// PageIndex is the zero-based page sequence the host verifies gapless.
	PageIndex int `json:"page_index,omitempty"`
	// TotalFacts is the satellite-declared fact total across all pages.
	// Zero means undeclared.
	TotalFacts int `json:"total_facts,omitempty"`
}

// PageContinuation carries the resume cursor back to the satellite. It
// travels only on continuation calls (never on the first call, which stays
// byte-identical to the legacy request), so satellites that never paginate
// never observe it.
type PageContinuation struct {
	// Cursor is the opaque token the satellite minted on the previous page.
	Cursor string `json:"cursor,omitempty"`
}

// CallResult is one decoded satellite call: the SDK result plus the optional
// v1alpha3 page continuation. A nil Page means legacy single-shot output.
type CallResult struct {
	Result sdkcollector.Result
	Page   *ResultPage
	// Cursor is the optional additive scope cursor update emitted on the final
	// page of a collector-sdk/v1alpha3 result. Nil when omitted.
	Cursor *ScopeCursorUpdate
	// InputLimit holds the typed figures the runner parsed from the
	// satellite's stderr record. It is set only when the call's result state
	// is not complete or unchanged and the record carried all three
	// allowlisted figures; raw stderr never leaves the runner (#9823).
	InputLimit *InputLimitFigures
	// Seed holds the typed NVD seed figures the runner parsed from the
	// satellite's stderr record. It is set only when the call's result state
	// is complete and the record carried all three allowlisted seed figures;
	// raw stderr never leaves the runner (#11387).
	Seed *SeedFigures
	// AWSReadTimings holds the typed AWS per-service and Inspector v2 posture
	// read timings the runner parsed from an aws satellite's stderr records;
	// raw stderr never leaves the runner (#12630).
	AWSReadTimings *AWSReadTimings
}

// PagedRunner is an optional Runner extension for satellites that speak the
// v1alpha3 pagination contract. Runners that do not implement it keep the
// exact legacy single-call path through RunCollector.
type PagedRunner interface {
	Runner
	RunPagedCollector(context.Context, Request) (CallResult, error)
}

// pagedWireResult decodes one stdout document with the page envelope
// promoted alongside the SDK result fields, so strict decoding still rejects
// unknown fields and trailing JSON while admitting both legacy and paged
// output. Numbers stay exact through UseNumber exactly as decodeSDKResult
// guarantees.
type pagedWireResult struct {
	sdkcollector.Result
	Page   *ResultPage        `json:"page,omitempty"`
	Cursor *ScopeCursorUpdate `json:"cursor,omitempty"`
}

// decodePagedSDKResult decodes exactly one SDK result with its optional page
// envelope and additive scope cursor update from either bounded runner stdout
// buffer.
func decodePagedSDKResult(payload []byte) (CallResult, error) {
	var wire pagedWireResult
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(&wire); err != nil {
		return CallResult{}, fmt.Errorf("%w: %w", ErrDecodeResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return CallResult{}, fmt.Errorf("%w: trailing JSON value", ErrDecodeResult)
		}
		return CallResult{}, fmt.Errorf("%w trailer: %w", ErrDecodeResult, err)
	}
	return CallResult{Result: wire.Result, Page: wire.Page, Cursor: wire.Cursor}, nil
}

// rejectPageEnvelope fails a single-call result that carries a page envelope.
// That path cannot fetch later pages, so accepting it would commit one page as
// the whole generation and silently drop the rest. The verdict is terminal:
// the same runner and satellite reproduce it on every retry. The message
// names no cursor, path, or other satellite-supplied value.
func rejectPageEnvelope(result sdkcollector.Result) error {
	if result.Page == nil {
		return nil
	}
	return extensionFailure{
		class:    FailureClassInvalidResult,
		terminal: true,
		cause:    errors.New("extension result carries a page envelope but the runner does not support paging"),
	}
}

// collectPagesWithCursor reassembles one claim's pages by re-invoking a paged
// runner until a final page closes the generation. It returns the assembled
// result (all pages' facts and statuses, first page's generation) plus any
// validated final-page cursor update so downstream stages observe one result.
// Every error is already an extensionFailure with its final class: runner
// failures stay launch failures, claim or generation drift is an identity
// mismatch, and sequence, version, total, or bound violations are invalid
// results. All are terminal except the launch failure, matching the legacy
// single-call mapping.
func (s *Source) collectPagesWithCursor(ctx context.Context, runner PagedRunner, request Request, relay *claimRelay) (sdkcollector.Result, *ScopeCursorUpdate, error) {
	maxPages := s.maxResultPages()
	var facts []sdkcollector.Fact
	var statuses []sdkcollector.Status
	var telemetry *sdkcollector.Telemetry
	var assembled sdkcollector.Result
	var pinnedGeneration sdkcollector.Generation
	var finalCursor *ScopeCursorUpdate
	pinned := false
	declaredTotal := 0
	pending := request
	for index := 0; ; index++ {
		if index >= maxPages {
			return sdkcollector.Result{}, nil, extensionFailure{
				class:    FailureClassInvalidResult,
				terminal: true,
				cause: fmt.Errorf(
					"extension result exceeded %d pages for one claim",
					maxPages,
				),
			}
		}
		call, err := runner.RunPagedCollector(ctx, pending)
		if err != nil {
			// A runner verdict that already classifies itself (for
			// example the terminal oversize failure) survives the
			// mapping, wrapped or not; everything else matches the
			// legacy single-call mapping where every runner error,
			// including a spent claim deadline surfacing through the
			// runner, is a launch failure.
			var failure extensionFailure
			if errors.As(err, &failure) {
				return sdkcollector.Result{}, nil, failure
			}
			return sdkcollector.Result{}, nil, extensionFailure{
				class: FailureClassLaunchFailure,
				cause: err,
			}
		}
		verdict := index > 0 && isVerdictPage(call)
		if err := s.checkPageEnvelope(call, index, index > 0); err != nil {
			return sdkcollector.Result{}, nil, err
		}
		if err := validateReturnedClaim(pending.Claim, call.Result.Claim); err != nil {
			return sdkcollector.Result{}, nil, extensionFailure{
				class:    FailureClassIdentityMismatch,
				terminal: true,
				cause:    err,
			}
		}
		if _, err := s.validator.ValidateResult(call.Result); err != nil {
			return sdkcollector.Result{}, nil, extensionFailure{
				class:    FailureClassInvalidResult,
				terminal: true,
				cause:    err,
			}
		}
		if err := s.validatePageScopeCursor(ctx, pending.Claim.CollectorKind, call); err != nil {
			return sdkcollector.Result{}, nil, err
		}
		if verdict {
			// A retryable or terminal continuation page ends the stream with
			// its own verdict. It carries no facts, so nothing commits, and
			// the earlier pages' facts and statuses are dropped rather than
			// stamped onto a failure result that must not carry them. The
			// generation and total pins guard a commit and are skipped: a
			// collector that refused an unreadable cursor never learned page
			// 0's observed_at or declared total. The claim echo and the SDK
			// validator above still bind the page to this claim (#10780).
			// The satellite figures follow the same rule: the verdict page's
			// own figures, or none, replace whatever an earlier partial page
			// printed, so they are never reported against a verdict they did
			// not accompany.
			relay.inputLimit = call.InputLimit
			relay.seed = call.Seed
			relay.awsReadTimings = call.AWSReadTimings
			return call.Result, nil, nil
		}
		if !pinned {
			pinnedGeneration = call.Result.Generation
			declaredTotal = pageTotal(call.Page)
			pinned = true
		} else if !sameGeneration(pinnedGeneration, call.Result.Generation) {
			return sdkcollector.Result{}, nil, extensionFailure{
				class:    FailureClassIdentityMismatch,
				terminal: true,
				cause:    errors.New("extension result generation changed mid-stream"),
			}
		}
		if declaredTotal != pageTotal(call.Page) {
			return sdkcollector.Result{}, nil, extensionFailure{
				class:    FailureClassInvalidResult,
				terminal: true,
				cause:    errors.New("extension result total_facts changed mid-stream"),
			}
		}
		if call.InputLimit != nil {
			relay.inputLimit = call.InputLimit
		}
		if call.Seed != nil {
			relay.seed = call.Seed
		}
		if call.AWSReadTimings != nil {
			relay.awsReadTimings = mergeAWSReadTimings(relay.awsReadTimings, call.AWSReadTimings)
		}
		if err := s.enforceFactQuota(ctx, scope.CollectorKind(pending.Claim.CollectorKind), len(facts)+len(call.Result.Facts)); err != nil {
			return sdkcollector.Result{}, nil, err
		}
		facts = append(facts, call.Result.Facts...)
		statuses = append(statuses, call.Result.Statuses...)
		telemetry = mergeTelemetryDeltas(telemetry, call.Result.Telemetry)
		assembled = call.Result
		if call.Page == nil || !call.Page.More {
			finalCursor = call.Cursor
			break
		}
		pending.Continuation = &PageContinuation{Cursor: call.Page.Cursor}
	}
	assembled.Facts = facts
	assembled.Statuses = statuses
	assembled.Telemetry = telemetry
	if declaredTotal > 0 && len(facts) != declaredTotal {
		return sdkcollector.Result{}, nil, extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause: fmt.Errorf(
				"extension result reassembled %d facts, want declared total %d",
				len(facts), declaredTotal,
			),
		}
	}
	assembled.Generation = pinnedGeneration
	return assembled, finalCursor, nil
}

// isVerdictPage reports whether a call is a failure verdict page: a retryable
// or terminal result with no facts. Such a page ends a stream without
// committing anything, so it may omit the page envelope (a collector that
// refused a continuation it could not decode has no page to report). A
// failure result that does carry facts is not a verdict page; it keeps failing
// the framing and SDK validation.
func isVerdictPage(call CallResult) bool {
	state := call.Result.State
	return (state == sdkcollector.ResultRetryable || state == sdkcollector.ResultTerminal) &&
		len(call.Result.Facts) == 0
}

// checkPageEnvelope enforces the stream framing before any content
// validation: pages must be versioned v1alpha3, indexed gaplessly from zero,
// and present on every call once a continuation opens the stream, except a
// verdict page (see isVerdictPage), which may omit the envelope. The page
// belongs only on CallResult.Page: collectPages never reads Result.Page, so a
// runner that set it could stop the stream after one page.
func (s *Source) checkPageEnvelope(call CallResult, index int, streamOpen bool) error {
	invalid := func(cause error) error {
		return extensionFailure{
			class:    FailureClassInvalidResult,
			terminal: true,
			cause:    cause,
		}
	}
	if call.Result.Page != nil {
		return invalid(errors.New("extension result carries a page envelope on the SDK result instead of the call result"))
	}
	if call.Page == nil {
		if streamOpen && !isVerdictPage(call) {
			return invalid(errors.New("extension result dropped its page envelope mid-stream"))
		}
		return nil
	}
	if call.Result.ProtocolVersion != collectorSDKProtocolV1Alpha3 {
		return invalid(fmt.Errorf(
			"extension result page requires protocol_version %q",
			collectorSDKProtocolV1Alpha3,
		))
	}
	if call.Page.PageIndex != index {
		return invalid(fmt.Errorf(
			"extension result page_index %d breaks the sequence at page %d",
			call.Page.PageIndex, index,
		))
	}
	// Result.Page is nil past the check above, and pagedWireResult shadows it
	// on decode, so the SDK validator never sees the page envelope and its
	// page rules are mirrored here: a continuation page must name its resume
	// cursor and carry a completable state, a final page must not carry a
	// cursor, and the declared total cannot be negative.
	if call.Page.TotalFacts < 0 {
		return invalid(errors.New("extension result total_facts must be >= 0"))
	}
	if call.Page.More {
		if strings.TrimSpace(call.Page.Cursor) == "" {
			return invalid(errors.New("extension result continuation is missing its cursor"))
		}
		switch call.Result.State {
		case sdkcollector.ResultComplete, sdkcollector.ResultPartial:
		default:
			// The state is extension-supplied and checked before SDK
			// validation, so only its bounded description (byte length and
			// an alphabet-restricted prefix) may reach the error (#9310).
			return invalid(fmt.Errorf(
				"extension result must not request continuation (state %s)",
				describeRejectedValue(string(call.Result.State)),
			))
		}
		return nil
	}
	if strings.TrimSpace(call.Page.Cursor) != "" {
		return invalid(errors.New("extension result final page must not carry a cursor"))
	}
	return nil
}

// pageTotal reads the declared cross-page fact total; a nil page is the
// legacy single-shot result and declares nothing.
func pageTotal(page *ResultPage) int {
	if page == nil {
		return 0
	}
	return page.TotalFacts
}

// sameGeneration compares the generation fields a satellite repeats on every
// page. The per-page SDK validator already pins the generation ID to the
// claim; this pins the rest, so a page cannot smuggle a different
// observation time, freshness hint, or deletion attestation into an otherwise
// identical generation.
func sameGeneration(first, next sdkcollector.Generation) bool {
	return first.ID == next.ID &&
		first.ObservedAt.Equal(next.ObservedAt) &&
		strings.TrimSpace(first.FreshnessHint) == strings.TrimSpace(next.FreshnessHint) &&
		first.TrustedDeletion == next.TrustedDeletion
}

func (s *Source) maxResultPages() int {
	if s.maxPages > 0 {
		return s.maxPages
	}
	return DefaultMaxResultPages
}
