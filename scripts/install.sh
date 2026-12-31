#!/bin/sh
# Install a prebuilt Eshu CLI binary from GitHub Releases with SHA256 verification.
#
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/eshu-hq/eshu/main/scripts/install.sh | sh
#
# Environment overrides:
#   ESHU_VERSION          Release tag (e.g. v0.2.0) or "latest" (default: latest)
#   ESHU_INSTALL_DIR      Destination directory (default: $HOME/.local/bin)
#   ESHU_RELEASE_BASE_URL Override base URL for offline tests or mirrors
#   ESHU_OS               Override uname -s (Linux, Darwin, linux, macos)
#   ESHU_ARCH             Override uname -m (x86_64, amd64, arm64, aarch64)
set -eu

REPO_SLUG="eshu-hq/eshu-cli"
tmp_dir=""
staged_bin=""

fail() {
  printf 'eshu install: error: %s\n' "$*" >&2
  exit 1
}

cleanup() {
  if [ -n "$staged_bin" ] && [ -e "$staged_bin" ]; then
    rm -f "$staged_bin"
  fi
  if [ -n "$tmp_dir" ] && [ -d "$tmp_dir" ]; then
    rm -rf "$tmp_dir"
  fi
}

trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

resolve_os() {
  raw_os="${ESHU_OS:-$(uname -s)}"
  case "$raw_os" in
    Linux | linux) printf 'linux\n' ;;
    Darwin | darwin | macos) printf 'macos\n' ;;
    *)
      fail "unsupported OS '${raw_os}'; supported targets: linux/x86_64, linux/arm64, macos/x86_64, macos/arm64"
      ;;
  esac
}

resolve_arch() {
  raw_arch="${ESHU_ARCH:-$(uname -m)}"
  case "$raw_arch" in
    x86_64 | amd64) printf 'x86_64\n' ;;
    arm64 | aarch64) printf 'arm64\n' ;;
    *)
      fail "unsupported architecture '${raw_arch}'; supported targets: linux/x86_64, linux/arm64, macos/x86_64, macos/arm64"
      ;;
  esac
}

resolve_base_url() {
  if [ -n "${ESHU_RELEASE_BASE_URL:-}" ]; then
    printf '%s\n' "${ESHU_RELEASE_BASE_URL%/}"
    return
  fi

  version="${ESHU_VERSION:-latest}"
  case "$version" in
    "" | latest)
      printf 'https://github.com/%s/releases/latest/download\n' "$REPO_SLUG"
      ;;
    . | .. | *[!A-Za-z0-9._+-]*)
      fail "invalid ESHU_VERSION '${version}'"
      ;;
    *)
      printf 'https://github.com/%s/releases/download/%s\n' "$REPO_SLUG" "$version"
      ;;
  esac
}

try_download_file() {
  url="$1"
  dest="$2"
  if command -v curl >/dev/null 2>&1; then
    case "$url" in
      https://*)
        curl --proto '=https' --tlsv1.2 -fsSL -o "$dest" -- "$url" 2>/dev/null
        ;;
      *)
        curl -fsSL -o "$dest" -- "$url" 2>/dev/null
        ;;
    esac
  elif command -v wget >/dev/null 2>&1; then
    case "$url" in
      https://*)
        wget --https-only --secure-protocol=TLSv1_2 -qO "$dest" -- "$url" 2>/dev/null
        ;;
      *)
        wget -qO "$dest" -- "$url" 2>/dev/null
        ;;
    esac
  else
    fail "curl or wget is required to download release assets"
  fi
}

download_file() {
  url="$1"
  dest="$2"
  if ! try_download_file "$url" "$dest"; then
    fail "failed to download ${url}"
  fi
}

download_checksums() {
  base="$1"
  dest="$2"
  if try_download_file "${base}/SHA256SUMS" "$dest"; then
    return 0
  fi
  rm -f "$dest"
  if try_download_file "${base}/SHA256SUMS.txt" "$dest"; then
    return 0
  fi
  rm -f "$dest"
  fail "failed to download SHA256SUMS or SHA256SUMS.txt from ${base}"
}

compute_sha256() {
  file_path="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    out="$(sha256sum "$file_path")" || fail "sha256sum failed for ${file_path}"
  elif command -v shasum >/dev/null 2>&1; then
    out="$(shasum -a 256 "$file_path")" || fail "shasum failed for ${file_path}"
  else
    fail "SHA256 verification requires sha256sum or shasum; refusing to install unverified binary"
  fi
  printf '%s\n' "$out" | awk '{ print tolower($1) }'
}

extract_expected_sha256() {
  sums_path="$1"
  asset_name="$2"
  awk -v target="$asset_name" '
    NF == 2 {
      name = $2
      sub(/^\*/, "", name)
      if (name == target) {
        sha = tolower($1)
        if (length(sha) != 64 || sha !~ /^[0-9a-f]+$/) {
          bad = 1
        }
        print sha
        count++
      }
    }
    END {
      if (bad || count != 1) {
        exit 1
      }
    }
  ' "$sums_path"
}

main() {
  os="$(resolve_os)"
  arch="$(resolve_arch)"
  asset="eshu-${os}-${arch}"
  base_url="$(resolve_base_url)"

  if [ -n "${ESHU_INSTALL_DIR:-}" ]; then
    install_dir="$ESHU_INSTALL_DIR"
  else
    if [ -z "${HOME:-}" ]; then
      fail "HOME is unset; set ESHU_INSTALL_DIR to choose an install directory"
    fi
    install_dir="${HOME}/.local/bin"
  fi
  if [ "$install_dir" != "/" ]; then
    install_dir="${install_dir%/}"
  fi

  tmp_dir="$(mktemp -d)" || fail "failed to create temporary directory"
  bin_file="${tmp_dir}/${asset}"
  sums_file="${tmp_dir}/SHA256SUMS"

  download_file "${base_url}/${asset}" "$bin_file"
  download_checksums "$base_url" "$sums_file"

  if ! expected_sha="$(extract_expected_sha256 "$sums_file" "$asset")" || [ -z "$expected_sha" ]; then
    fail "asset '${asset}' is missing or invalid in SHA256SUMS; refusing to install"
  fi

  actual_sha="$(compute_sha256 "$bin_file")"
  if [ -z "$actual_sha" ] || [ "$actual_sha" != "$expected_sha" ]; then
    fail "SHA256 mismatch for ${asset} (expected ${expected_sha}, got ${actual_sha:-<empty>}); refusing to install"
  fi

  mkdir -p "$install_dir" || fail "failed to create install directory '${install_dir}'"
  staged_bin="$(mktemp "${install_dir}/.eshu.tmp.XXXXXX")" || fail "failed to create staged file in '${install_dir}'"
  cp "$bin_file" "$staged_bin" || fail "failed to stage binary in '${install_dir}'"
  chmod 0755 "$staged_bin" || fail "failed to mark binary executable"
  mv -f "$staged_bin" "${install_dir}/eshu" || fail "failed to move binary into '${install_dir}/eshu'"
  staged_bin=""

  printf 'Installed %s to %s/eshu (sha256: %s)\n' "$asset" "$install_dir" "$actual_sha"
  case ":${PATH:-}:" in
    *":${install_dir}:"*) ;;
    *)
      printf "Add %s to your PATH:\n  export PATH=\"%s:\$PATH\"\n" "$install_dir" "$install_dir"
      ;;
  esac
  printf 'Note: to run the full local stack use Docker Compose (eshu-deploy), use eshu local for workspace-local SQLite indexing, or run ./scripts/install-local-binaries.sh from a core checkout to build host binaries.\n'
}

main "$@"
