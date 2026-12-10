// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coordinator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	awsfreshness "github.com/eshu-hq/eshu/go/internal/coordinator/aws/freshness"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// TestAWSFreshnessComponentHandoffErrorDefersShortly proves a failed
// admission write on the component route keeps the triggers: they return to
// queued with the short not_before delay (reason handoff_error), are counted
// as handoff_error_deferred (not handoff_deferred), are logged at WARN, and are
// never marked failed. The admission error still reaches the caller.
func TestAWSFreshnessComponentHandoffErrorDefersShortly(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	instance := securityActivation(t, now)
	admissionErr := errors.New("admission unavailable")
	store := &fakeRunLookupStore{fakeStore: &fakeStore{createRunErr: admissionErr}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "gd-1", "123456789012", "us-east-1", "guardduty", now),
		awsComponentTrigger(t, "sh-1", "123456789012", "us-east-1", "securityhub", now),
	}}
	counter := &recordingAWSFreshnessCounter{}
	service := awsComponentFreshnessService(store, triggers, counter, now)
	var logs bytes.Buffer
	service.Logger = slog.New(slog.NewJSONHandler(&logs, nil))

	err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{instance})
	if !errors.Is(err, admissionErr) {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want the admission error", err)
	}
	if len(triggers.failedIDs) != 0 || len(triggers.handedOffIDs) != 0 {
		t.Fatalf("failed/handed off = %v/%v, want neither", triggers.failedIDs, triggers.handedOffIDs)
	}
	if len(triggers.deferredIDs) != 2 {
		t.Fatalf("deferred = %v, want both triggers", triggers.deferredIDs)
	}
	for _, notBefore := range triggers.deferredNotBefore {
		if want := now.Add(awsFreshnessOpenTargetRetryDelay); !notBefore.Equal(want) {
			t.Fatalf("not_before = %s, want %s", notBefore, want)
		}
	}
	// The error deferral carries its own action value so dashboards can tell
	// a failing admission write apart from a normal rate-limit or open-target
	// deferral. The literal pins the exported label value.
	if counter.count("handoff_error_deferred") != 2 {
		t.Fatalf("actions = %v, want two handoff_error_deferred", counter.actions)
	}
	if counter.count(awsFreshnessActionDeferred) != 0 || counter.count(awsFreshnessActionFailed) != 0 {
		t.Fatalf("actions = %v, want no %s and no %s", counter.actions, awsFreshnessActionDeferred, awsFreshnessActionFailed)
	}
	if !hasWarnRecord(t, logs.String(), "handoff_error", "handoff_error_deferred") {
		t.Fatalf("logs = %s, want a WARN record with reason handoff_error and action handoff_error_deferred", logs.String())
	}
}

// TestAWSFreshnessInTreeHandoffErrorStillFails proves the in-tree route keeps
// its behaviour: a failed admission write marks its triggers failed with
// workflow_handoff_failed. Only the component route defers.
func TestAWSFreshnessInTreeHandoffErrorStillFails(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, time.December, 10, 9, 40, 0, 0, time.UTC)
	admissionErr := errors.New("admission unavailable")
	store := &fakeRunLookupStore{fakeStore: &fakeStore{createRunErr: admissionErr}}
	triggers := &fakeAWSFreshnessTriggerStore{claimed: []awsfreshness.StoredTrigger{
		awsComponentTrigger(t, "l-1", "123456789012", "us-east-1", "lambda", now),
	}}
	service := awsComponentFreshnessService(store, triggers, &recordingAWSFreshnessCounter{}, now)

	err := service.scheduleAWSFreshnessWork(context.Background(), now, []workflow.CollectorInstance{testServiceAWSInstance(now)})
	if !errors.Is(err, admissionErr) {
		t.Fatalf("scheduleAWSFreshnessWork() error = %v, want the admission error", err)
	}
	if len(triggers.deferredIDs) != 0 || len(triggers.failedIDs) != 1 || triggers.failureClass != "workflow_handoff_failed" {
		t.Fatalf("deferred = %v failed = %v class %q, want one workflow_handoff_failed", triggers.deferredIDs, triggers.failedIDs, triggers.failureClass)
	}
}

// hasWarnRecord reports whether a JSON slog stream holds a WARN record whose
// reason and action attributes are reason and action.
func hasWarnRecord(t *testing.T, stream, reason, action string) bool {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(stream), "\n") {
		if line == "" {
			continue
		}
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("decode log line %q: %v", line, err)
		}
		if record["level"] == "WARN" && record["reason"] == reason && record["action"] == action {
			return true
		}
	}
	return false
}
