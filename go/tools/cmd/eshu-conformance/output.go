// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/runner"
)

func renderReport(w io.Writer, report runner.SuiteReport, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return fmt.Errorf("encode JSON report: %w", err)
		}
		return nil
	}

	passed, failed, skipped := report.Counts()
	if _, err := fmt.Fprintf(w, "Suite: %s [%s] (%dms)\n", report.Suite, strings.ToUpper(string(report.Status)), report.DurationMs); err != nil {
		return fmt.Errorf("write report header: %w", err)
	}
	for _, c := range report.Checks {
		tag := strings.ToUpper(string(c.Status))
		line := fmt.Sprintf("  [%s] %s (%dms)", tag, c.Name, c.DurationMs)
		if c.Detail != "" {
			line += " — " + c.Detail
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return fmt.Errorf("write check row: %w", err)
		}
		if c.Error != "" {
			for _, errLine := range strings.Split(strings.TrimRight(c.Error, "\n"), "\n") {
				if _, err := fmt.Fprintf(w, "         %s\n", errLine); err != nil {
					return fmt.Errorf("write check error: %w", err)
				}
			}
		}
	}
	if _, err := fmt.Fprintf(w, "Summary: %d passed, %d failed, %d skipped\n", passed, failed, skipped); err != nil {
		return fmt.Errorf("write report summary: %w", err)
	}
	return nil
}
