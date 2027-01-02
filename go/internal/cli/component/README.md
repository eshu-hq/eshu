# CLI Component Command Bodies

## Purpose

The logic behind the `eshu component` command family, extracted from
`go/cmd/eshu-admin` so it lives where tests can import
it. It covers the local package-manager operations (inspect, verify, install,
list, enable, disable, uninstall, export-instances), the extension conformance runner wrapper,
index verification for publication gates, the collector scaffolder behind
`component init collector`, the advisory extraction-readiness and
schema-versions reports, and the API-backed inventory and diagnostics
readbacks.

## Ownership boundary

This package owns rendering and orchestration only. Manifest, policy, and
registry semantics stay in `go/internal/workflow/component`; conformance execution in
`go/internal/conformance/extension`; index validation in
`go/internal/collector/discovery/component`; readiness policy in `go/internal/correlation/extraction`;
fact schema tables in `go/internal/facts`. On the other side, everything
process-bound stays in `go/cmd/eshu-admin`: cobra flag resolution, the
`ESHU_COMPONENT_HOME` / `ESHU_HOME` fallback chain, the HTTP client, the
transport-failure classifier, and the envelope-code-to-exit-code table. A
Run function receives plain values and a writer, and returns the error the
command exits with.

The one thing that crosses back the other way is flag *names*. Five Run
functions reject empty input with `--<flag> is required`, which puts a flag
name in operator-facing output, so this package declares those five names
(`flags.go`) and `go/cmd/eshu-admin` registers the constants rather than repeating
the strings. Reading flag values is still entirely the wrapper's job.

## Exported surface

The `Run*` functions are one-per-subcommand command bodies; `FetchInventory`,
`FetchDiagnostics`, and `FinishAPI` serve the two API-backed subcommands over
the `EnvelopeFetcher` interface; `Envelope` / `EnvelopeError` are the
canonical response shape; `CLIOutput` and its members are the
`eshu.component.cli.v1` JSON payload. `InstanceFlag`, `VersionFlag`,
`InitIDFlag`, `InitPublisherFlag`, and `InitFactKindFlag` are the flag names
this package renders in its required-input errors, consumed by `go/cmd/eshu-admin`
at registration. `FallbackString` and `FallbackList` (`fallback.go`) order a
passed flag, an environment value, and the flag default; `UnionList` merges a
revoke flag with its environment list so a flag never empties a deny list. The
wrapper reads the flag state and the environment and passes plain values in. See `doc.go` for the
godoc contract.

## Dependencies

`go/internal/workflow/component` (imported as `componentcore` to avoid shadowing the
package name), `go/internal/collector/discovery/component`, `go/internal/conformance/extension`,
`go/internal/correlation/extraction`, `go/internal/facts`, `go/internal/scope`, and
`gopkg.in/yaml.v3` for index decoding. No cobra anywhere in the dependency
closure (`go list -deps | rg spf13` is empty) and no direct `net/http`
import: the transport arrives through `EnvelopeFetcher`.

## Telemetry

None. These are CLI command bodies; their observable surface is the rendered
output itself.

## Gotchas / invariants

- Behavior preservation is the extraction's contract: rendered bytes and
  returned errors must match what `go/cmd/eshu-admin` produced before the move.
  Error text is operator-facing output -- do not add wrapping prefixes, which
  is also why several returns carry `//nolint:wrapcheck` justifications.
- Two JSON conventions coexist deliberately. The component payload and the
  API envelope disable HTML escaping (`writeJSON`); the extraction-readiness
  and schema-versions surfaces keep the encoder default and escape it. Do not
  unify them -- that changes emitted bytes.
- The envelope readers in `values.go` were forked from the legacy trace
  helpers during the component extraction. The sibling read-only CLI
  packages moved to `eshu-hq/eshu-cli`, leaving this package as the sole
  surviving in-tree copy, so an edit to a reader lands here alone.
- A flag name that appears in an error message belongs in `flags.go`, not in
  a literal. The extraction first copied `"instance"`, `"version"`, `"id"`,
  `"publisher"`, and `"fact-kind"` here as literals while `go/cmd/eshu-admin` kept
  its own constants, which meant renaming a flag in the wrapper would have
  left these messages naming a flag the CLI no longer had. Adding a sixth
  such message means adding a sixth constant and a row in
  `TestComponentRequiredFlagNamesAreRegistered`.
- `newCollectorSpec` resolves the scaffold output directory against the
  process working directory (`filepath.Abs`), the one piece of process state
  this package touches.
- The scaffold's `go.mod` (collector SDK pin and `go` directive) and
  `spec.compatibleCore` track `templates/collector/`, the reference template
  the public extension docs tell authors to pin.
  `TestCollectorScaffoldPinsMatchReferenceTemplate` writes a scaffold and fails
  when they drift, so bump the template and the scaffold together.
- `loadComponentIndex` deliberately replaces the file-read error with a fixed
  message so an operator's local path never leaks into archivable output.
- `RunIndexVerify` reports discovery metadata only. A verified rule-pack
  listing never installs, enables, or grants runtime trust. Reserved
  `reducer` entries fail closed.

## Related docs

- the repository license-header policy (scaffold templates carry
  publisher-owned headers)
- `specs/remote-validation-proofs.v1.yaml` (`prod-component-extension-inventory`,
  deployed proof of the inventory readback)
