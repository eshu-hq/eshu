// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeprovenance

import (
	"testing"

	sdkcodeprovenance "github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
)

var _ *Method = (*sdkcodeprovenance.Method)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/codeprovenance",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance",
		Pins: map[string]sdklockstep.Pin{
			"LegacyConfidence":             {Local: LegacyConfidence, SDK: sdkcodeprovenance.LegacyConfidence, Want: 0.95},
			"MethodCompilerTypeCheck":      {Local: MethodCompilerTypeCheck, SDK: sdkcodeprovenance.MethodCompilerTypeCheck, Want: "compiler_type_check"},
			"MethodCrossRepoExportPackage": {Local: MethodCrossRepoExportPackage, SDK: sdkcodeprovenance.MethodCrossRepoExportPackage, Want: "cross_repo_export_package"},
			"MethodDeclared":               {Local: MethodDeclared, SDK: sdkcodeprovenance.MethodDeclared, Want: "declared"},
			"MethodImportBinding":          {Local: MethodImportBinding, SDK: sdkcodeprovenance.MethodImportBinding, Want: "import_binding"},
			"MethodRepoUniqueName":         {Local: MethodRepoUniqueName, SDK: sdkcodeprovenance.MethodRepoUniqueName, Want: "repo_unique_name"},
			"MethodSCIP":                   {Local: MethodSCIP, SDK: sdkcodeprovenance.MethodSCIP, Want: "scip"},
			"MethodSameFile":               {Local: MethodSameFile, SDK: sdkcodeprovenance.MethodSameFile, Want: "same_file"},
			"MethodScopeUniqueName":        {Local: MethodScopeUniqueName, SDK: sdkcodeprovenance.MethodScopeUniqueName, Want: "scope_unique_name"},
			"MethodTypeInferred":           {Local: MethodTypeInferred, SDK: sdkcodeprovenance.MethodTypeInferred, Want: "type_inferred"},
			"MethodUnspecified":            {Local: MethodUnspecified, SDK: sdkcodeprovenance.MethodUnspecified, Want: "unspecified"},
		},
	})
}
