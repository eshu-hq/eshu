#!/usr/bin/env bash
# Fake go for scripts/test-run-coreserve-live-consumer.sh. FAKE_LIVE_TESTS
# names the live tests the real package declares; FAKE_GO_MODE shapes the
# test2json stream the runner must account for.
set -euo pipefail
printf 'go %s\n' "$*" >>"${FAKE_CALLS}"
[[ "${PWD}" == */go/coreserve ]] || exit 10
[[ "${GOWORK:-}" == off && "${GOFLAGS:-}" == -mod=readonly ]] || exit 11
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
    mode="${FAKE_GO_MODE:-pass}"
    if [[ "${mode}" == build_fail ]]; then
      # A compile error: no test ever starts, only the package fails.
      printf '{"Action":"output","Package":"github.com/eshu-hq/eshu/go/coreserve","Output":"FAIL\\tgithub.com/eshu-hq/eshu/go/coreserve [build failed]\\n"}\n'
      printf '{"Action":"fail","Package":"github.com/eshu-hq/eshu/go/coreserve"}\n'
      exit 1
    fi
    read -r -a names <<<"${FAKE_LIVE_TESTS}"
    first="${names[0]}"
    printf '{"Action":"run","Test":"TestHermeticNeighbour"}\n'
    [[ "${mode}" != malformed ]] || printf '{"Action":"pass","Test":"Test\n'
    action=pass
    [[ "${mode}" != skip_other ]] || action=skip
    printf '{"Action":"%s","Test":"TestHermeticNeighbour"}\n' "${action}"
    status=0
    for name in "${names[@]}"; do
      [[ "${mode}" == omit && "${name}" == "${first}" ]] && continue
      printf '{"Action":"run","Test":"%s"}\n' "${name}"
      if [[ "${mode}" == skip_subtest && "${name}" == "${first}" ]]; then
        printf '{"Action":"run","Test":"%s/child"}\n' "${name}"
        printf '{"Action":"skip","Test":"%s/child"}\n' "${name}"
      fi
      action=pass
      [[ "${mode}" == skip && "${name}" == "${first}" ]] && action=skip
      if [[ "${mode}" == fail && "${name}" == "${first}" ]]; then
        action=fail
        status=1
      fi
      printf '{"Action":"%s","Test":"%s"}\n' "${action}" "${name}"
    done
    if [[ "${mode}" == duplicate ]]; then
      printf '{"Action":"pass","Test":"%s"}\n' "${first}"
    fi
    package_action=pass
    [[ "${status}" -eq 0 ]] || package_action=fail
    if [[ "${mode}" != no_package ]]; then
      printf '{"Action":"%s","Package":"github.com/eshu-hq/eshu/go/coreserve"}\n' "${package_action}"
    fi
    exit "${status}"
    ;;
  *) exit 19 ;;
esac
