#!/bin/sh
# Installs the latest release of cheapshot, after checking the archive against the checksums of that release.
set -eu

REPO="newsdiff/cheapshot"
INSTALL_DIR="${CHEAPSHOT_INSTALL_DIR:-/usr/local/bin}"

fail() {
  echo "$1" >&2
  exit 1
}

detect_platform() {
  case "$(uname -s)" in
    Darwin) os="darwin" ;;
    Linux)  os="linux" ;;
    *) fail "Unsupported system: $(uname -s)" ;;
  esac

  case "$(uname -m)" in
    x86_64|amd64)  arch="amd64" ;;
    aarch64|arm64) arch="arm64" ;;
    *) fail "Unsupported architecture: $(uname -m)" ;;
  esac
}

sha256_of() {
  if command -v sha256sum >/dev/null; then
    sha256sum "$1"
  elif command -v shasum >/dev/null; then
    shasum -a 256 "$1"
  else
    fail "Neither sha256sum nor shasum is here to check the download. Nothing was installed."
  fi
}

main() {
  detect_platform
  version=$(curl -fsSL "https://api.github.com/repos/${REPO}/releases/latest" | grep '"tag_name"' | cut -d'"' -f4)
  [ -n "$version" ] || fail "Failed to determine the latest version"

  archive="cheapshot_${os}_${arch}.tar.gz"
  release="https://github.com/${REPO}/releases/download/${version}"
  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT

  echo "Downloading cheapshot ${version} for ${os}/${arch}..."
  curl -fsSL "${release}/${archive}" -o "${tmpdir}/${archive}"
  curl -fsSL "${release}/checksums.txt" -o "${tmpdir}/checksums.txt"

  want=$(awk -v name="$archive" '$2 == name { print $1 }' "${tmpdir}/checksums.txt")
  [ -n "$want" ] || fail "checksums.txt of ${version} does not name ${archive}. Nothing was installed."
  got=$(sha256_of "${tmpdir}/${archive}")
  [ "${got%% *}" = "$want" ] || fail "${archive} does not match checksums.txt of ${version}. Nothing was installed."

  tar -xzf "${tmpdir}/${archive}" -C "$tmpdir" cheapshot
  mkdir -p "$INSTALL_DIR" 2>/dev/null || true
  if [ -w "$INSTALL_DIR" ]; then
    install -m 755 "${tmpdir}/cheapshot" "$INSTALL_DIR/cheapshot"
  else
    echo "You cannot write to ${INSTALL_DIR}, so sudo is used to install there."
    sudo mkdir -p "$INSTALL_DIR"
    sudo install -m 755 "${tmpdir}/cheapshot" "$INSTALL_DIR/cheapshot"
  fi

  echo "cheapshot ${version} is installed: ${INSTALL_DIR}/cheapshot"
}

main
