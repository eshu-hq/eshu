// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	gg "github.com/eshu-hq/eshu/go/tools/internal/goldengate"
)

// JSONFinding is the machine-readable wire representation of one finding.
type JSONFinding struct {
	Phase    string `json:"phase"`
	Check    string `json:"check"`
	OK       bool   `json:"ok"`
	Required bool   `json:"required"`
	Detail   string `json:"detail"`
}

// JSONSummary summarizes pass and failure counts in a JSON report.
type JSONSummary struct {
	Pass          int  `json:"pass"`
	RequiredFail  int  `json:"required_fail"`
	AdvisoryWarn  int  `json:"advisory_warn"`
	Passed        bool `json:"passed"`
	ElapsedSecond int  `json:"elapsed_seconds"`
}

// JSONReport is emitted when eshu-e2e runs with -json.
type JSONReport struct {
	CorpusID string        `json:"corpus_id"`
	Summary  JSONSummary   `json:"summary"`
	Findings []JSONFinding `json:"findings"`
}

// WriteReport renders report either as structured JSON or crisp human-readable
// plain-English output.
func WriteReport(w io.Writer, corpusID string, elapsed time.Duration, report *gg.Report, asJSON bool) error {
	if !asJSON {
		report.Write(w)
		return nil
	}
	var pass, reqFail, advWarn int
	findings := make([]JSONFinding, 0, len(report.Findings))
	for _, f := range report.Findings {
		switch {
		case f.OK:
			pass++
		case f.Required:
			reqFail++
		default:
			advWarn++
		}
		findings = append(findings, JSONFinding{
			Phase:    f.Phase,
			Check:    f.Check,
			OK:       f.OK,
			Required: f.Required,
			Detail:   f.Detail,
		})
	}
	out := JSONReport{
		CorpusID: corpusID,
		Summary: JSONSummary{
			Pass:          pass,
			RequiredFail:  reqFail,
			AdvisoryWarn:  advWarn,
			Passed:        !report.Failed(),
			ElapsedSecond: int(elapsed.Round(time.Second).Seconds()),
		},
		Findings: findings,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(out); err != nil {
		return fmt.Errorf("evaluate: encode JSON report: %w", err)
	}
	return nil
}
