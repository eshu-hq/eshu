#!/usr/bin/env bash
# Fake docker for scripts/test-run-coreserve-live-consumer.sh. It records
# every call and keeps one container as a marker file.
set -euo pipefail
printf '%s\n' "$*" >>"${FAKE_CALLS}"
case "$1" in
  pull)
    [[ "${FAKE_DOCKER_PULL_MODE:-pass}" != fail ]] || exit 1
    ;;
  inspect)
    [[ -f "${FAKE_CONTAINER}" ]] || exit 1
    if [[ "$*" == *'{{.Id}}'* ]]; then printf '%064d\n' 0; fi
    if [[ "$*" == *'"eshu.fixture"'* ]]; then printf '%s\n' "${FAKE_DOCKER_OWNER:-coreserve-live-consumer}"; fi
    if [[ "$*" == *'"eshu.fixture-id"'* ]]; then printf 'testfixture\n'; fi
    if [[ "$*" == *'"eshu.fixture-token"'* ]]; then
      printf '%s\n' "$(<"${FAKE_CONTAINER_TOKEN}")"
    fi
    ;;
  run)
    [[ ! -f "${FAKE_CONTAINER}" ]] || exit 1
    : >"${FAKE_CONTAINER}"
    env_file=''
    previous=''
    for argument in "$@"; do
      if [[ "${argument}" == eshu.fixture-token=* ]]; then
        printf '%s\n' "${argument#eshu.fixture-token=}" >"${FAKE_CONTAINER_TOKEN}"
      fi
      [[ "${previous}" != --env-file ]] || env_file="${argument}"
      previous="${argument}"
    done
    # The password reaches the container only through the env file; record
    # its mode and content outside FAKE_CALLS so the argv log stays secret-free.
    if [[ -n "${env_file}" && -f "${env_file}" ]]; then
      printf 'mode=%s content=%s\n' "$(stat -c %a "${env_file}")" "$(<"${env_file}")" >"${FAKE_ENVFILE_INFO}"
    fi
    printf '%064d\n' 0
    ;;
  port) printf '127.0.0.1:15432\n' ;;
  exec)
    if [[ "$*" == *'server_version_num'* ]]; then printf '%s\n' "${FAKE_DOCKER_VERSION:-180007|18.7}"; fi
    if [[ "$*" == *'eshu_schema_migrations'* ]]; then printf '%s\n' "${FAKE_DOCKER_MIGRATIONS:-42}"; fi
    ;;
  rm) rm -f "${FAKE_CONTAINER}" "${FAKE_CONTAINER_TOKEN}" ;;
  *) exit 9 ;;
esac
