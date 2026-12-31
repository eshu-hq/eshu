// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package admission

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"
)

// TestAdmissionIntentWriterDefaultsGlobalGateOn pins the surviving
// constructor contract after the default-off projector variant was
// deleted: with no admission env set, AdmissionIntentWriter wraps the
// inner writer with the default global marks instead of returning it
// unwrapped.
func TestAdmissionIntentWriterDefaultsGlobalGateOn(t *testing.T) {
	t.Parallel()

	inner := &recordingReducerIntentWriter{}
	writer, err := AdmissionIntentWriter(postgres.SQLDB{}, inner, mapGetenv(nil), nil, nil)
	if err != nil {
		t.Fatalf("AdmissionIntentWriter() error = %v, want nil", err)
	}
	admission, ok := writer.(reducerAdmissionWriter)
	if !ok {
		t.Fatalf("writer type = %T, want reducerAdmissionWriter", writer)
	}
	if admission.inner != inner {
		t.Fatalf("admission inner = %v, want the caller's inner writer", admission.inner)
	}
	if admission.config.HighWaterMark != defaultReducerAdmissionHighWaterMark {
		t.Fatalf("HighWaterMark = %d, want default %d",
			admission.config.HighWaterMark, defaultReducerAdmissionHighWaterMark)
	}
	if admission.config.RetryingHighWaterMark != defaultReducerAdmissionRetryingHighWaterMark {
		t.Fatalf("RetryingHighWaterMark = %d, want default %d",
			admission.config.RetryingHighWaterMark, defaultReducerAdmissionRetryingHighWaterMark)
	}
	if _, ok := admission.depthReader.(*observer.QueueObserverStore); !ok {
		t.Fatalf("admission depthReader type = %T, want *observer.QueueObserverStore", admission.depthReader)
	}
}

// TestAdmissionIntentWriterExplicitZeroMarksReturnInner pins the
// opt-out path: explicitly zeroing both global marks (with the
// per-source leg unconfigured) disables the gate, so the caller gets
// its inner writer back unwrapped.
func TestAdmissionIntentWriterExplicitZeroMarksReturnInner(t *testing.T) {
	t.Parallel()

	inner := &recordingReducerIntentWriter{}
	writer, err := AdmissionIntentWriter(postgres.SQLDB{}, inner, mapGetenv(map[string]string{
		reducerAdmissionHighWaterMarkEnv:         "0",
		reducerAdmissionRetryingHighWaterMarkEnv: "0",
	}), nil, nil)
	if err != nil {
		t.Fatalf("AdmissionIntentWriter() error = %v, want nil", err)
	}
	if writer != inner {
		t.Fatalf("writer = %T, want the inner writer unwrapped", writer)
	}
}

// TestAdmissionIntentWriterRejectsMisconfiguration pins the fail-fast
// construction contract while the gate is enabled: a missing inner
// writer, a missing database handle, or an unparsable mark is a
// startup error, never a silently ungated writer.
func TestAdmissionIntentWriterRejectsMisconfiguration(t *testing.T) {
	t.Parallel()

	inner := &recordingReducerIntentWriter{}
	tests := []struct {
		name  string
		build func() error
	}{
		{
			name: "nil inner",
			build: func() error {
				_, err := AdmissionIntentWriter(postgres.SQLDB{}, nil, mapGetenv(nil), nil, nil)
				return err
			},
		},
		{
			name: "nil database",
			build: func() error {
				_, err := AdmissionIntentWriter(nil, inner, mapGetenv(nil), nil, nil)
				return err
			},
		},
		{
			name: "unparsable high-water mark",
			build: func() error {
				_, err := AdmissionIntentWriter(postgres.SQLDB{}, inner, mapGetenv(map[string]string{
					reducerAdmissionHighWaterMarkEnv: "many",
				}), nil, nil)
				return err
			},
		},
		{
			name: "negative high-water mark",
			build: func() error {
				_, err := AdmissionIntentWriter(postgres.SQLDB{}, inner, mapGetenv(map[string]string{
					reducerAdmissionHighWaterMarkEnv: "-1",
				}), nil, nil)
				return err
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if err := tc.build(); err == nil {
				t.Fatal("AdmissionIntentWriter() error = nil, want a startup error")
			}
		})
	}
}
