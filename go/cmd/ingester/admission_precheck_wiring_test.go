// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	reduceradmission "github.com/eshu-hq/eshu/go/internal/reducer/engine/admission"
)

func TestIngesterProjectorServiceWiresAdmissionPrechecker(t *testing.T) {
	t.Parallel()

	svc, err := buildIngesterProjectorService(queryErrorDB{}, lightweightCanonicalWriter{}, func(string) string { return "" }, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildIngesterProjectorService() error = %v", err)
	}
	if svc.AdmissionPrechecker == nil {
		t.Fatal("buildIngesterProjectorService() AdmissionPrechecker = nil, want non-nil under default global admission marks")
	}

	// Explicit zero global marks disables the pre-check.
	offSvc, err := buildIngesterProjectorService(queryErrorDB{}, lightweightCanonicalWriter{}, func(key string) string {
		switch key {
		case "ESHU_REDUCER_ADMISSION_HIGH_WATER_MARK", "ESHU_REDUCER_ADMISSION_RETRYING_HIGH_WATER_MARK":
			return "0"
		default:
			return ""
		}
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildIngesterProjectorService(disabled) error = %v", err)
	}
	if offSvc.AdmissionPrechecker != nil {
		t.Fatalf("buildIngesterProjectorService(disabled) AdmissionPrechecker = %T, want nil", offSvc.AdmissionPrechecker)
	}

	// Local lightweight profile skips the admission writer and pre-check.
	lightSvc, err := buildIngesterProjectorService(queryErrorDB{}, lightweightCanonicalWriter{}, func(key string) string {
		if key == "ESHU_QUERY_PROFILE" {
			return "local_lightweight"
		}
		return ""
	}, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildIngesterProjectorService(local_lightweight) error = %v", err)
	}
	if lightSvc.AdmissionPrechecker != nil {
		t.Fatalf("buildIngesterProjectorService(local_lightweight) AdmissionPrechecker = %T, want nil", lightSvc.AdmissionPrechecker)
	}

	// Sanity check helper matches what wiring uses.
	w, err := ingesterAdmissionIntentWriter(queryErrorDB{}, func(string) string { return "" }, nil, nil)
	if err != nil {
		t.Fatalf("ingesterAdmissionIntentWriter() error = %v", err)
	}
	if reduceradmission.AdmissionPrecheckerFromWriter(w) == nil {
		t.Fatal("AdmissionPrecheckerFromWriter(ingester default writer) = nil, want non-nil")
	}
}
