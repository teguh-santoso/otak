#!/usr/bin/env sh
# One-line installer untuk otak (Linux, macOS, Termux/Android).
# Pakai:
#   curl -fsSL https://raw.githubusercontent.com/teguh-santoso/otak/main/install.sh | sh
#
# Opsi env:
#   OTAK_INSTALL_DIR  folder tujuan binary (default: ~/.local/bin atau $PREFIX/bin di Termux)
#   OTAK_VERSION      versi rilis (default: latest)

set -eu

REPO="teguh-santoso/otak"
BIN_NAME="otak"

say() { printf "%s\n" "$*"; }
err() { printf "otak-install: %s\n" "$*" >&2; exit 1; }

detect_os() {
  uname_s=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$uname_s" in
    linux*)  echo "linux" ;;
    darwin*) echo "darwin" ;;
    msys*|mingw*|cygwin*) err "Di Windows, gunakan installer PowerShell:\n  irm https://raw.githubusercontent.com/$REPO/main/install.ps1 | iex" ;;
    *) err "OS belum didukung: $uname_s" ;;
  esac
}

detect_arch() {
  uname_m=$(uname -m | tr '[:upper:]' '[:lower:]')
  case "$uname_m" in
    x86_64|amd64)   echo "amd64" ;;
    aarch64|arm64)  echo "arm64" ;;
    *) err "Arsitektur CPU belum didukung: $uname_m" ;;
  esac
}

choose_install_dir() {
  if [ -n "${OTAK_INSTALL_DIR:-}" ]; then
    echo "$OTAK_INSTALL_DIR"
    return
  fi
  if [ -n "${PREFIX:-}" ] && [ -d "$PREFIX/bin" ]; then
    # Termux / Android
    echo "$PREFIX/bin"
    return
  fi
  if [ -w "/usr/local/bin" ]; then
    echo "/usr/local/bin"
    return
  fi
  echo "$HOME/.local/bin"
}

download() {
  url="$1"
  out="$2"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$url" -o "$out"
  elif command -v wget >/dev/null 2>&1; then
    wget -qO "$out" "$url"
  else
    err "Butuh 'curl' atau 'wget' untuk mengunduh otak."
  fi
}

try_release_download() {
  os="$1"
  arch="$2"
  dest="$3"
  ver="${OTAK_VERSION:-latest}"
  asset="otak-${os}-${arch}"
  if [ "$ver" = "latest" ]; then
    url="https://github.com/${REPO}/releases/latest/download/${asset}"
  else
    url="https://github.com/${REPO}/releases/download/${ver}/${asset}"
  fi
  say "Mencoba mengunduh binary siap pakai (${asset})..."
  if download "$url" "$dest" 2>/dev/null; then
    chmod +x "$dest"
    return 0
  fi
  return 1
}

build_from_source() {
  dest="$1"
  if ! command -v go >/dev/null 2>&1; then
    err "Belum ada binary rilis untuk versi ini dan Go belum terpasang di komputer ini.\nPasang Go dari https://go.dev/dl/ lalu jalankan ulang perintah ini."
  fi
  if ! command -v git >/dev/null 2>&1; then
    err "Butuh 'git' untuk build dari source."
  fi
  say "Binary rilis belum tersedia — membangun otak dari source (memerlukan Go)..."
  tmpdir=$(mktemp -d)
  trap 'rm -rf "$tmpdir"' EXIT
  git clone --depth 1 "https://github.com/${REPO}.git" "$tmpdir/otak" >/dev/null 2>&1
  (cd "$tmpdir/otak" && go build -trimpath -ldflags "-s -w" -o "$dest" ./cmd/otak)
  chmod +x "$dest"
}

main() {
  os=$(detect_os)
  arch=$(detect_arch)
  install_dir=$(choose_install_dir)
  mkdir -p "$install_dir"

  tmpbin=$(mktemp)
  trap 'rm -f "$tmpbin"' EXIT

  if ! try_release_download "$os" "$arch" "$tmpbin"; then
    build_from_source "$tmpbin"
  fi

  mv "$tmpbin" "${install_dir}/${BIN_NAME}"
  chmod +x "${install_dir}/${BIN_NAME}"

  say ""
  say "Berhasil! otak terpasang di: ${install_dir}/${BIN_NAME}"
  "${install_dir}/${BIN_NAME}" version || true

  case ":${PATH}:" in
    *":${install_dir}:"*) ;;
    *)
      say ""
      say "Catatan: tambahkan folder berikut ke PATH agar perintah 'otak' bisa langsung diketik:"
      say "  export PATH=\"${install_dir}:\$PATH\""
      ;;
  esac

  say ""
  say "Langkah selanjutnya:"
  say "  1. Siapkan vault & hubungkan ke AI (mis. Hermes):  otak setup hermes"
  say "  2. Buka aplikasi catatan di browser:               otak ui"
}

main "$@"
