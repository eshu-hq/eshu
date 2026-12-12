// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"slices"
	"strconv"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
)

const (
	awsMsgServiceRead = "service read"
	awsMsgPostureRead = "posture read"
	awsPostureService = "inspector2"
)

var (
	awsServiceReadToken = []byte(`"` + awsMsgServiceRead + `"`)
	awsPostureReadToken = []byte(`"` + awsMsgPostureRead + `"`)
)

// extraAWSCollectorServices are AWS live-collector service names declared by
// eshu-collector-aws-cloud (internal/live/config.go SupportedServices) that
// are not scheduled through coordinator/aws/freshness. Together with
// awsfreshness.SupportedServiceKinds() they form the static host-canonical
// superset chosen for forward compatibility without relaying arbitrary
// satellite strings.
var extraAWSCollectorServices = []string{
	"ssm_host_inventory",
	"trustedadvisor",
}

// knownAWSServices maps every host-recognized AWS service name to its
// host-owned constant string. Callers retain only the map value, never the
// satellite's decoded string, preserving the no-raw-satellite-string rule.
var knownAWSServices = func() map[string]string {
	kinds := awsfreshness.SupportedServiceKinds()
	vocab := make(map[string]string, len(kinds)+len(extraAWSCollectorServices))
	for _, k := range kinds {
		vocab[k] = k
	}
	for _, k := range extraAWSCollectorServices {
		vocab[k] = k
	}
	return vocab
}()

// AWSServiceReadTiming is the summed duration_ms of one AWS service's
// validated "service read" stderr records for a claim (eshu-hq/eshu#12630).
// Service is always a host-owned constant from the static AWS service
// vocabulary, never a satellite-allocated string.
type AWSServiceReadTiming struct {
	Service    string
	DurationMS int64
}

// AWSPostureReadFigures are the summed Inspector v2 "posture read" stderr
// figures for a claim (eshu-hq/eshu#12630). Numbers only.
type AWSPostureReadFigures struct {
	DurationMS    int64
	CoveragePages int64
	FindingPages  int64
	Rows          int64
}

// AWSReadTimings holds the allowlisted per-service read timings, optional
// Inspector v2 posture read figures, dropped prefilter-matched record count,
// and scan-truncation signal parsed from an AWS collector satellite's stderr
// (eshu-hq/eshu#12630). Services is sorted ascending by canonical service name;
// Posture is nil when the claim emitted no valid "posture read" record.
type AWSReadTimings struct {
	Services       []AWSServiceReadTiming
	Posture        *AWSPostureReadFigures
	DroppedRecords int64
	Truncated      bool
}

// canonicalAWSService maps a satellite-supplied AWS service name to the
// host-owned constant string, returning ("", false) when the name is not in
// the host's static AWS service vocabulary.
func canonicalAWSService(name string) (string, bool) {
	canon, ok := knownAWSServices[name]
	return canon, ok
}

const (
	awsKeyMsg uint32 = 1 << iota
	awsKeyService
	awsKeyDurationMS
	awsKeyCoveragePages
	awsKeyFindingPages
	awsKeyRows
	awsKeyTime
	awsKeyLevel
	awsKeyAccountID
	awsKeyRegion
	awsKeyPass
	awsKeyOutcome
	awsKeyStopReason
	awsKeyErrorCode
	awsKeySDKRetries
	awsKeyCycleType
	awsKeyCycleSliceRows
	awsKeyCycleShardRows
	awsKeyCycleClaims
	awsKeyCycleAgeSeconds
	awsKeyCycleComplete
)

const (
	awsServiceReadForbiddenKeys = awsKeyCoveragePages |
		awsKeyFindingPages |
		awsKeyRows |
		awsKeyStopReason |
		awsKeyCycleType |
		awsKeyCycleSliceRows |
		awsKeyCycleShardRows |
		awsKeyCycleClaims |
		awsKeyCycleAgeSeconds |
		awsKeyCycleComplete
	awsServiceReadRequiredKeys  = awsKeyService | awsKeyDurationMS
	awsPostureReadForbiddenKeys = awsKeyPass
	awsPostureReadRequiredKeys  = awsKeyDurationMS | awsKeyCoveragePages | awsKeyFindingPages
)

type awsDiscardKind uint8

const (
	awsDiscardString awsDiscardKind = iota + 1
	awsDiscardNonNegInt
	awsDiscardBool
)

type awsDiscardKeySpec struct {
	bit  uint32
	kind awsDiscardKind
}

// awsDiscardKeys maps the non-relayed context keys emitted by
// eshu-collector-aws-cloud's slog JSON lines (collect_read.go and
// inspector2_posture_tail.go, including #108 cycle fields and #112
// sdk_retries) to their duplicate-detection bit and strict JSON type. Values
// are strictly type-validated and immediately discarded without storing
// satellite strings.
var awsDiscardKeys = map[string]awsDiscardKeySpec{
	"time":              {bit: awsKeyTime, kind: awsDiscardString},
	"level":             {bit: awsKeyLevel, kind: awsDiscardString},
	"account_id":        {bit: awsKeyAccountID, kind: awsDiscardString},
	"region":            {bit: awsKeyRegion, kind: awsDiscardString},
	"pass":              {bit: awsKeyPass, kind: awsDiscardString},
	"outcome":           {bit: awsKeyOutcome, kind: awsDiscardString},
	"stop_reason":       {bit: awsKeyStopReason, kind: awsDiscardString},
	"error_code":        {bit: awsKeyErrorCode, kind: awsDiscardString},
	"sdk_retries":       {bit: awsKeySDKRetries, kind: awsDiscardNonNegInt},
	"cycle_type":        {bit: awsKeyCycleType, kind: awsDiscardString},
	"cycle_slice_rows":  {bit: awsKeyCycleSliceRows, kind: awsDiscardNonNegInt},
	"cycle_shard_rows":  {bit: awsKeyCycleShardRows, kind: awsDiscardNonNegInt},
	"cycle_claims":      {bit: awsKeyCycleClaims, kind: awsDiscardNonNegInt},
	"cycle_age_seconds": {bit: awsKeyCycleAgeSeconds, kind: awsDiscardNonNegInt},
	"cycle_complete":    {bit: awsKeyCycleComplete, kind: awsDiscardBool},
}

type parsedAWSTimingLine struct {
	isPosture     bool
	service       string
	durationMS    int64
	coveragePages int64
	findingPages  int64
	rows          int64
}

func parseAWSReadTimingLine(line []byte) (parsedAWSTimingLine, bool) {
	dec := json.NewDecoder(bytes.NewReader(line))
	tok, err := dec.Token()
	if err != nil {
		return parsedAWSTimingLine{}, false
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return parsedAWSTimingLine{}, false
	}
	var (
		seen uint32
		msg  string
		out  parsedAWSTimingLine
	)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return parsedAWSTimingLine{}, false
		}
		key, ok := keyTok.(string)
		if !ok {
			return parsedAWSTimingLine{}, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return parsedAWSTimingLine{}, false
		}
		if !applyAWSTimingField(key, raw, &seen, &msg, &out) {
			return parsedAWSTimingLine{}, false
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return parsedAWSTimingLine{}, false
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return parsedAWSTimingLine{}, false
	}
	if _, err := dec.Token(); err != io.EOF {
		return parsedAWSTimingLine{}, false
	}
	switch msg {
	case awsMsgServiceRead:
		if seen&awsServiceReadForbiddenKeys != 0 || seen&awsServiceReadRequiredKeys != awsServiceReadRequiredKeys {
			return parsedAWSTimingLine{}, false
		}
		return out, true
	case awsMsgPostureRead:
		if seen&awsPostureReadForbiddenKeys != 0 || seen&awsPostureReadRequiredKeys != awsPostureReadRequiredKeys {
			return parsedAWSTimingLine{}, false
		}
		if seen&awsKeyService != 0 && out.service != awsPostureService {
			return parsedAWSTimingLine{}, false
		}
		out.isPosture = true
		return out, true
	default:
		return parsedAWSTimingLine{}, false
	}
}

func applyAWSTimingField(key string, raw json.RawMessage, seen *uint32, msg *string, out *parsedAWSTimingLine) bool {
	if spec, ok := awsDiscardKeys[key]; ok {
		if *seen&spec.bit != 0 {
			return false
		}
		switch spec.kind {
		case awsDiscardString:
			if !isStrictJSONString(raw) {
				return false
			}
		case awsDiscardNonNegInt:
			if _, ok := parseStrictNonNegInt64(raw); !ok {
				return false
			}
		case awsDiscardBool:
			if !isStrictJSONBool(raw) {
				return false
			}
		default:
			return false
		}
		*seen |= spec.bit
		return true
	}
	switch key {
	case "msg":
		if *seen&awsKeyMsg != 0 {
			return false
		}
		val, ok := parseStrictJSONString(raw)
		if !ok || (val != awsMsgServiceRead && val != awsMsgPostureRead) {
			return false
		}
		*seen |= awsKeyMsg
		*msg = val
		return true
	case "service":
		if *seen&awsKeyService != 0 {
			return false
		}
		val, ok := parseStrictJSONString(raw)
		if !ok {
			return false
		}
		canon, ok := canonicalAWSService(val)
		if !ok {
			return false
		}
		*seen |= awsKeyService
		out.service = canon
		return true
	case "duration_ms":
		return decodeAWSIntField(raw, awsKeyDurationMS, seen, &out.durationMS)
	case "coverage_pages":
		return decodeAWSIntField(raw, awsKeyCoveragePages, seen, &out.coveragePages)
	case "finding_pages":
		return decodeAWSIntField(raw, awsKeyFindingPages, seen, &out.findingPages)
	case "rows":
		return decodeAWSIntField(raw, awsKeyRows, seen, &out.rows)
	default:
		return false
	}
}

func decodeAWSIntField(raw json.RawMessage, bit uint32, seen *uint32, dst *int64) bool {
	if *seen&bit != 0 {
		return false
	}
	val, ok := parseStrictNonNegInt64(raw)
	if !ok {
		return false
	}
	*seen |= bit
	*dst = val
	return true
}

func isStrictJSONString(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) >= 2 && trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"' && json.Valid(trimmed)
}

func isStrictJSONBool(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return bytes.Equal(trimmed, []byte("true")) || bytes.Equal(trimmed, []byte("false"))
}

func parseStrictJSONString(raw json.RawMessage) (string, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' || trimmed[len(trimmed)-1] != '"' {
		return "", false
	}
	var out string
	if err := json.Unmarshal(trimmed, &out); err != nil {
		return "", false
	}
	return out, true
}

func parseStrictNonNegInt64(raw json.RawMessage) (int64, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (len(trimmed) > 1 && trimmed[0] == '0') {
		return 0, false
	}
	for _, b := range trimmed {
		if b < '0' || b > '9' {
			return 0, false
		}
	}
	val, err := strconv.ParseInt(string(trimmed), 10, 64)
	if err != nil || val < 0 {
		return 0, false
	}
	return val, true
}

func saturatingAddInt64(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func sortedAWSServiceTimings(totals map[string]int64) []AWSServiceReadTiming {
	if len(totals) == 0 {
		return nil
	}
	out := make([]AWSServiceReadTiming, 0, len(totals))
	for svc, ms := range totals {
		out = append(out, AWSServiceReadTiming{Service: svc, DurationMS: ms})
	}
	slices.SortFunc(out, func(a, b AWSServiceReadTiming) int {
		if a.Service < b.Service {
			return -1
		}
		if a.Service > b.Service {
			return 1
		}
		return 0
	})
	return out
}

// mergeAWSReadTimings combines two per-page AWSReadTimings into one, summing
// per-service durations, posture counters, and dropped record counts with
// saturating int64 arithmetic and ORing scan truncation.
func mergeAWSReadTimings(dst, src *AWSReadTimings) *AWSReadTimings {
	if src == nil {
		return dst
	}
	if dst == nil {
		return cloneAWSReadTimings(src)
	}
	totals := make(map[string]int64, len(dst.Services)+len(src.Services))
	for _, entry := range dst.Services {
		totals[entry.Service] = saturatingAddInt64(totals[entry.Service], entry.DurationMS)
	}
	for _, entry := range src.Services {
		totals[entry.Service] = saturatingAddInt64(totals[entry.Service], entry.DurationMS)
	}
	var posture *AWSPostureReadFigures
	if dst.Posture != nil || src.Posture != nil {
		posture = &AWSPostureReadFigures{}
		if dst.Posture != nil {
			*posture = *dst.Posture
		}
		if src.Posture != nil {
			posture.DurationMS = saturatingAddInt64(posture.DurationMS, src.Posture.DurationMS)
			posture.CoveragePages = saturatingAddInt64(posture.CoveragePages, src.Posture.CoveragePages)
			posture.FindingPages = saturatingAddInt64(posture.FindingPages, src.Posture.FindingPages)
			posture.Rows = saturatingAddInt64(posture.Rows, src.Posture.Rows)
		}
	}
	return &AWSReadTimings{
		Services:       sortedAWSServiceTimings(totals),
		Posture:        posture,
		DroppedRecords: saturatingAddInt64(dst.DroppedRecords, src.DroppedRecords),
		Truncated:      dst.Truncated || src.Truncated,
	}
}

func cloneAWSReadTimings(src *AWSReadTimings) *AWSReadTimings {
	if src == nil {
		return nil
	}
	out := &AWSReadTimings{
		DroppedRecords: src.DroppedRecords,
		Truncated:      src.Truncated,
	}
	if len(src.Services) > 0 {
		out.Services = append([]AWSServiceReadTiming(nil), src.Services...)
	}
	if src.Posture != nil {
		p := *src.Posture
		out.Posture = &p
	}
	return out
}
