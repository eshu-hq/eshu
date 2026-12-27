// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package codeprovenance

import sdkcodeprovenance "github.com/eshu-hq/eshu-sdk/runtimecontract/codeprovenance"

// Method aliases sdkcodeprovenance.Method for core callers.
type Method = sdkcodeprovenance.Method

// Constants aliasing sdkcodeprovenance for core callers.
const (
	LegacyConfidence             = sdkcodeprovenance.LegacyConfidence
	MethodCompilerTypeCheck      = sdkcodeprovenance.MethodCompilerTypeCheck
	MethodCrossRepoExportPackage = sdkcodeprovenance.MethodCrossRepoExportPackage
	MethodDeclared               = sdkcodeprovenance.MethodDeclared
	MethodImportBinding          = sdkcodeprovenance.MethodImportBinding
	MethodRepoUniqueName         = sdkcodeprovenance.MethodRepoUniqueName
	MethodSCIP                   = sdkcodeprovenance.MethodSCIP
	MethodSameFile               = sdkcodeprovenance.MethodSameFile
	MethodScopeUniqueName        = sdkcodeprovenance.MethodScopeUniqueName
	MethodTypeInferred           = sdkcodeprovenance.MethodTypeInferred
	MethodUnspecified            = sdkcodeprovenance.MethodUnspecified
)

// Variables and functions aliasing sdkcodeprovenance for core callers.
var (
	Classified = sdkcodeprovenance.Classified
	Confidence = sdkcodeprovenance.Confidence
	IsInferred = sdkcodeprovenance.IsInferred
	Reason     = sdkcodeprovenance.Reason
	Valid      = sdkcodeprovenance.Valid
)
