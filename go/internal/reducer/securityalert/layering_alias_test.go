// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package securityalert

import (
	"reflect"
	"testing"

	alertmatch "github.com/eshu-hq/eshu/go/internal/contract/pkg/identity/alert"
)

func TestSecurityAlertFilterAlias(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(SecurityAlertReconciliationFactFilter{}) != reflect.TypeOf(alertmatch.SecurityAlertReconciliationFactFilter{}) {
		t.Fatal("SecurityAlertReconciliationFactFilter must alias packageidentity/alert")
	}
}
