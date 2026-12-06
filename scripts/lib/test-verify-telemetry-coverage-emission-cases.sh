#!/usr/bin/env bash
# Check (5) synchronous-instrument emission regression cases for
# test-verify-telemetry-coverage.sh.
#
# Sourced by scripts/test-verify-telemetry-coverage.sh to keep the orchestrator
# under the repo's 500-line cap. Reuses init_repo(), expect_pass(), and
# expect_fail_with().

# make_emission_repo <name> creates a minimal repo with two synchronous
# instruments registered on inst.<Field> in instruments.go, documented in
# telemetry-coverage.md, and referenced in go/internal/reducer/service.go.
make_emission_repo() {
  local dir
  dir="$(init_repo "$1")"
  cat >>"${dir}/go/internal/telemetry/instruments.go" <<'GO'
type Instruments struct {
	ClaimCount metric.Int64Counter
	RunCount   metric.Int64Counter
}

func RegisterSync(meter metric.Meter) (*Instruments, error) {
	inst := &Instruments{}
	var err error
	inst.ClaimCount, err = meter.Int64Counter("eshu_dp_sync_claim_total")
	if err != nil {
		return nil, err
	}
	inst.RunCount, err = meter.Int64Counter("eshu_dp_sync_run_total")
	if err != nil {
		return nil, err
	}
	return inst, nil
}
GO
  cat >>"${dir}/docs/internal/observability/telemetry-coverage.md" <<'MD'
| sync claim | go/internal/reducer/service.go:1 | `eshu_dp_sync_claim_total` | reducer runtime |
| sync run | go/internal/reducer/service.go:2 | `eshu_dp_sync_run_total` | reducer runtime |
MD
  cat >"${dir}/go/internal/reducer/service.go" <<'GO'
package reducer

func Emit(claim, run any) (any, any) {
	// Reference both synchronous instrument fields outside instruments.go.
	_ = "ClaimCount"
	_ = "RunCount"
	return claim, run
}
GO
  git -C "${dir}" add .
  git -C "${dir}" commit -q -m "add synchronous instruments with emission references"
  printf '%s\n' "${dir}"
}

# Case E1 (GREEN): all synchronous instruments referenced in non-test Go code.
case_emit_clean="$(make_emission_repo case-emit-clean)"
expect_pass "passes when every synchronous instrument is referenced outside instruments.go" "${case_emit_clean}"

# Case E2 (RED): one synchronous instrument is registered and documented, but
# never referenced anywhere outside instruments.go.
case_emit_dead="$(make_emission_repo case-emit-dead)"
cat >"${case_emit_dead}/go/internal/reducer/service.go" <<'GO'
package reducer

func Emit() {
	_ = "ClaimCount"
}
GO
git -C "${case_emit_dead}" add .
git -C "${case_emit_dead}" commit -q -m "drop RunCount emission reference"
expect_fail_with "fails when a synchronous instrument is registered and documented but never emitted" \
  "${case_emit_dead}" 'instruments.go registers `RunCount` but nothing outside instruments.go references it'

# Case E3 (RED): referencing a synchronous instrument ONLY in a *_test.go file
# must not satisfy check (5) — production code still never emits it.
case_emit_test_only="$(make_emission_repo case-emit-test-only)"
cat >"${case_emit_test_only}/go/internal/reducer/service.go" <<'GO'
package reducer

func Emit() {
	_ = "ClaimCount"
}
GO
cat >"${case_emit_test_only}/go/internal/reducer/service_test.go" <<'GO'
package reducer

func TestEmit() {
	_ = "RunCount"
}
GO
git -C "${case_emit_test_only}" add .
git -C "${case_emit_test_only}" commit -q -m "reference RunCount only in test file"
expect_fail_with "fails when a synchronous instrument is referenced only in *_test.go" \
  "${case_emit_test_only}" 'instruments.go registers `RunCount` but nothing outside instruments.go references it'

# Case E4 (RED): whole-word boundary check — referencing RunCountExtra (a
# longer identifier containing RunCount as a prefix) must not satisfy RunCount.
case_emit_prefix="$(make_emission_repo case-emit-prefix)"
cat >"${case_emit_prefix}/go/internal/reducer/service.go" <<'GO'
package reducer

func Emit() {
	_ = "ClaimCount"
	_ = "RunCountExtra"
}
GO
git -C "${case_emit_prefix}" add .
git -C "${case_emit_prefix}" commit -q -m "replace RunCount with RunCountExtra prefix collision"
expect_fail_with "fails when only a longer identifier containing the field name as a prefix exists" \
  "${case_emit_prefix}" 'instruments.go registers `RunCount` but nothing outside instruments.go references it'

# Case E5 (RED): empty-result search-failure guard — if zero registered
# synchronous instruments match anywhere outside instruments.go, fail loudly
# with the search-failure diagnostic rather than emitting per-field dead lines.
case_emit_none="$(make_emission_repo case-emit-none)"
cat >"${case_emit_none}/go/internal/reducer/service.go" <<'GO'
package reducer

func Emit() {}
GO
git -C "${case_emit_none}" add .
git -C "${case_emit_none}" commit -q -m "remove all synchronous instrument references"
expect_fail_with "fails loudly with search-failure diagnostic when zero sync instruments match" \
  "${case_emit_none}" 'the instrument reference scan matched nothing at all'
