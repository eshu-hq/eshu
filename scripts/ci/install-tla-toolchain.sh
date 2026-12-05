#!/usr/bin/env bash
# install-tla-toolchain.sh - fetch the pinned TLC model checker and a pinned
# Temurin JRE into a cache directory, verifying every download by sha256
# before it is used (#12040). The same script runs locally and in CI, so the
# formal-spec gate checks the specs with byte-identical tools everywhere.
#
# Pins:
#   - tla2tools.jar v1.7.4 (the Xenophanes release). Its release notes publish
#     sha1 bee4a54f3ee3d4afc347c3240ec2d9e93b075104; the sha256 below is of
#     that same file. v1.7.4 fixes tlaplus/tlaplus#971 (multi-worker liveness
#     checking could miss a violation); the gate still runs one worker.
#   - Temurin JRE 21.0.9+10, sha256 values from Adoptium's published
#     .sha256.txt files for each platform tarball.
#
# The cache directory is ESHU_TLA_TOOLS_DIR (default:
# ${XDG_CACHE_HOME:-$HOME/.cache}/eshu/tla-toolchain). A downloaded jar or
# archive already in the cache is re-verified on every run, so a corrupted or
# swapped download fails closed. The JRE tree unpacked from a verified archive
# is reused without being hashed again. On success the script prints two lines,
# JAVA=<path to java> and TLA2TOOLS=<path to jar>, for the caller to read.
#
# Usage: scripts/ci/install-tla-toolchain.sh
# Exit codes: 0 ready; 1 download or checksum failure; 2 unsupported platform.
set -euo pipefail

readonly tla_version="v1.7.4"
readonly tla_sha256="936a262061c914694dfd669a543be24573c45d5aa0ff20a8b96b23d01e050e88"
readonly jre_tag="jdk-21.0.9+10"
readonly jre_file_version="21.0.9_10"

cache_dir="${ESHU_TLA_TOOLS_DIR:-${XDG_CACHE_HOME:-${HOME}/.cache}/eshu/tla-toolchain}"

die() {
	printf 'install-tla-toolchain: %s\n' "$*" >&2
	exit 1
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print $1}'
	else
		shasum -a 256 "$1" | awk '{print $1}'
	fi
}

# fetch_verified downloads url to dest unless dest already exists, then
# verifies dest against want. A mismatch deletes dest and fails.
fetch_verified() {
	local url="$1" dest="$2" want="$3"
	if [[ ! -f "${dest}" ]]; then
		local tmp="${dest}.partial"
		curl -fsSL --retry 3 --retry-delay 2 -o "${tmp}" "${url}" || die "download failed: ${url}"
		mv "${tmp}" "${dest}"
	fi
	local got
	got="$(sha256_of "${dest}")"
	if [[ "${got}" != "${want}" ]]; then
		rm -f "${dest}"
		die "sha256 mismatch for ${dest}: got ${got}, want ${want}"
	fi
}

os="$(uname -s)"
arch="$(uname -m)"
case "${os}/${arch}" in
	Linux/x86_64) jre_platform="x64_linux"; jre_sha256="aeab55d064a1a27a3744b0880b9b414077b4ed2b1790817eea3df60aec946431" ;;
	Linux/aarch64 | Linux/arm64) jre_platform="aarch64_linux"; jre_sha256="1d041073c65e834bdb4da732485a54ff829859dcd1549e7992f15bd73341be29" ;;
	Darwin/arm64) jre_platform="aarch64_mac"; jre_sha256="1f7f6506b598e85d7d8ff8b36563d98657d2d81b16bfca3cd242d7906cfbd11b" ;;
	Darwin/x86_64) jre_platform="x64_mac"; jre_sha256="945abc49249f1e89a2a6a008d70d63dc42b25bbe5e1711ff97aeec70063008d2" ;;
	*)
		printf 'install-tla-toolchain: unsupported platform %s/%s\n' "${os}" "${arch}" >&2
		exit 2
		;;
esac

mkdir -p "${cache_dir}"

jar="${cache_dir}/tla2tools-${tla_version}.jar"
fetch_verified "https://github.com/tlaplus/tlaplus/releases/download/${tla_version}/tla2tools.jar" "${jar}" "${tla_sha256}"

jre_archive_name="OpenJDK21U-jre_${jre_platform}_hotspot_${jre_file_version}.tar.gz"
jre_archive="${cache_dir}/${jre_archive_name}"
jre_url="https://github.com/adoptium/temurin21-binaries/releases/download/${jre_tag/+/%2B}/${jre_archive_name}"
fetch_verified "${jre_url}" "${jre_archive}" "${jre_sha256}"

# The extracted tree is keyed by the verified archive's digest, so a new pin
# never reuses an old extraction.
jre_dir="${cache_dir}/jre-${jre_sha256:0:16}"
if [[ ! -d "${jre_dir}" ]]; then
	staging="${jre_dir}.partial"
	rm -rf "${staging}"
	mkdir -p "${staging}"
	tar -xzf "${jre_archive}" -C "${staging}" --strip-components=1 || die "extract failed: ${jre_archive}"
	mv "${staging}" "${jre_dir}"
fi

if [[ -x "${jre_dir}/bin/java" ]]; then
	java_bin="${jre_dir}/bin/java"
elif [[ -x "${jre_dir}/Contents/Home/bin/java" ]]; then
	java_bin="${jre_dir}/Contents/Home/bin/java"
else
	die "no java binary under ${jre_dir}"
fi

printf 'JAVA=%s\n' "${java_bin}"
printf 'TLA2TOOLS=%s\n' "${jar}"
