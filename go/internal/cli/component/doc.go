// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package component holds the command bodies of the `eshu component` family:
// registry operations (RunInspect, RunVerify, RunInstall, RunList, RunEnable,
// RunDisable, RunUninstall, RunExportInstances), conformance runs (RunConform), index
// verification (RunIndexVerify), the collector scaffolder (RunInitCollector),
// the advisory readiness and schema reports (RunExtractionReadiness,
// RunSchemaVersions), and the API-backed inventory/diagnostics readbacks
// (FetchInventory, FetchDiagnostics, FinishAPI).
//
// The package reads no cobra flags, no environment variables, and no exit
// codes: go/cmd/eshu-admin resolves all of that and passes plain values in, which
// is what makes these bodies testable outside the binary. It does name five
// flags, because it prints them: InstanceFlag, VersionFlag, InitIDFlag,
// InitPublisherFlag, and InitFactKindFlag are the flags the Run functions
// reject empty input with ("--<flag> is required"), so they are declared here
// and go/cmd/eshu-admin registers what this package declares rather than repeating
// the strings. Every function renders
// its own success and failure output onto the writer it is given -- text by
// default, the eshu.component.cli.v1 payload (CLIOutput) under --json -- and
// returns the error the command should exit with. Mapping that error onto a
// process exit code stays in go/cmd/eshu-admin.
//
// The API commands consume the canonical Eshu envelope through the
// EnvelopeFetcher interface, declared here because the concrete HTTP client
// lives in package main and cannot be imported. The envelope readers in
// values.go were forked from the legacy trace* helpers during the
// component extraction; the sibling read-only CLI packages moved to
// eshu-hq/eshu-cli, leaving this package as the sole surviving in-tree copy.
//
// RunInitCollector's generated go.mod (collector SDK pin and go directive) and
// manifest spec.compatibleCore track templates/collector, the reference
// template the public extension docs tell new authors to pin; a scaffold test
// fails when the two drift.
package component
