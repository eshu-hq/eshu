#!/usr/bin/env bash
# Fake go for scripts/test-run-coreserve-live-consumer.sh. FAKE_LIVE_TESTS
# and FAKE_MUTATION_LIVE_TESTS name the live tests the real go/coreserve and
# core admin mutation packages declare; FAKE_GO_MODE and FAKE_MUTATION_MODE
# shape the test2json stream the runner must account for in each phase.
set -euo pipefail
printf 'go %s\n' "$*" >>"${FAKE_CALLS}"
[[ "${GOWORK:-}" == off && "${GOFLAGS:-}" == -mod=readonly ]] || exit 11
coreserve_package='github.com/eshu-hq/eshu/go/coreserve'
mutation_package='github.com/eshu-hq/eshu/go/internal/core/admin/mutation'

# emit_stream PACKAGE MODE NAMES...: prints one package's test2json events.
emit_stream() {
  local package="$1" mode="$2" first="$3" name action status=0 package_action=pass
  shift 2
  if [[ "${mode}" == build_fail ]]; then
    # A compile error: no test ever starts, only the package fails.
    printf '{"Action":"output","Package":"%s","Output":"FAIL\\t%s [build failed]\\n"}\n' "${package}" "${package}"
    printf '{"Action":"fail","Package":"%s"}\n' "${package}"
    return 1
  fi
  printf '{"Action":"run","Test":"TestHermeticNeighbour"}\n'
  [[ "${mode}" != malformed ]] || printf '{"Action":"pass","Test":"Test\n'
  action=pass
  [[ "${mode}" != skip_other ]] || action=skip
  printf '{"Action":"%s","Test":"TestHermeticNeighbour"}\n' "${action}"
  for name in "$@"; do
    [[ "${mode}" == omit && "${name}" == "${first}" ]] && continue
    printf '{"Action":"run","Test":"%s"}\n' "${name}"
    if [[ "${mode}" == skip_subtest && "${name}" == "${first}" ]]; then
      printf '{"Action":"run","Test":"%s/child"}\n' "${name}"
      printf '{"Action":"skip","Test":"%s/child"}\n' "${name}"
    fi
    action=pass
    [[ "${mode}" == skip && "${name}" == "${first}" ]] && action=skip
    if [[ "${mode}" == fail_buried && "${name}" == "${first}" ]]; then
      printf '{"Action":"output","Test":"%s","Output":"    fake_test.go:92: FAILURE-MARKER %s\\n"}\n' "${name}" "${name}"
    fi
    if [[ "${mode}" == unfinished && "${name}" == "${first}" ]]; then
      # A panic or test timeout: the test never reaches a terminal event.
      printf '{"Action":"output","Test":"%s","Output":"panic: PANIC-MARKER\\n"}\n' "${name}"
      status=1
      continue
    fi
    if [[ ( "${mode}" == fail || "${mode}" == fail_buried ) && "${name}" == "${first}" ]]; then
      action=fail
      status=1
    fi
    printf '{"Action":"%s","Test":"%s"}\n' "${action}" "${name}"
  done
  if [[ "${mode}" == fail_buried ]]; then
    # A chatty passing test after the failure pushes it out of any tail.
    printf '{"Action":"run","Test":"TestTrailingNoise"}\n'
    for _ in $(seq 1 40); do
      printf '{"Action":"output","Test":"TestTrailingNoise","Output":"PASS-NOISE\\n"}\n'
    done
    printf '{"Action":"pass","Test":"TestTrailingNoise"}\n'
  fi
  if [[ "${mode}" == duplicate ]]; then
    printf '{"Action":"pass","Test":"%s"}\n' "${first}"
  fi
  [[ "${status}" -eq 0 ]] || package_action=fail
  if [[ "${mode}" != no_package ]]; then
    printf '{"Action":"%s","Package":"%s"}\n' "${package_action}" "${package}"
  fi
  return "${status}"
}

case "${PWD}" in
  */go/coreserve)
    dsn='postgres://postgres:0123456789abcdef0123456789abcdef@127.0.0.1:15432/eshu_coreserve_live?sslmode=disable'
    case "$1" in
      list)
        [[ "$*" == 'list -m -f {{.Version}} github.com/eshu-hq/eshu/go' ]] || exit 12
        printf 'v0.0.0-20990101000000-000000000000\n'
        ;;
      run)
        [[ "$*" == 'run ./internal/corebootstrap -disposable' ]] || exit 13
        [[ "${ESHU_POSTGRES_DSN:-}" == "${dsn}" ]] || exit 14
        [[ "${FAKE_GO_MODE:-pass}" != bootstrap_fail ]] || exit 1
        ;;
      test)
        [[ "$*" == 'test -json -count=1 -timeout=4m .' ]] || exit 15
        [[ "${ESHU_POSTGRES_DSN:-}" == "${dsn}" && "${ESHU_POSTGRES_DISPOSABLE:-}" == 1 ]] || exit 16
        read -r -a names <<<"${FAKE_LIVE_TESTS}"
        emit_stream "${coreserve_package}" "${FAKE_GO_MODE:-pass}" "${names[@]}"
        ;;
      *) exit 19 ;;
    esac
    ;;
  */go)
    # The admin mutation tests take the cluster's administrative DSN: they
    # create, bootstrap, and drop their own disposable database.
    dsn='postgres://postgres:0123456789abcdef0123456789abcdef@127.0.0.1:15432/postgres?sslmode=disable'
    [[ "$*" == 'test -json -count=1 -timeout=8m ./internal/core/admin/mutation/' ]] || exit 17
    [[ "${ESHU_POSTGRES_DSN:-}" == "${dsn}" && "${ESHU_POSTGRES_DISPOSABLE:-}" == 1 ]] || exit 18
    read -r -a names <<<"${FAKE_MUTATION_LIVE_TESTS}"
    mode="${FAKE_MUTATION_MODE:-pass}"
    package="${mutation_package}"
    if [[ "${mode}" == wrong_package ]]; then
      package="${coreserve_package}"
      mode=pass
    fi
    emit_stream "${package}" "${mode}" "${names[@]}"
    ;;
  *) exit 10 ;;
esac
