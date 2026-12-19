#!/bin/sh
# Installs niceday to ~/.local/bin (or $NICEDAY_BIN). No sudo, and no other files changed.
set -eu

main() {
  repo=https://github.com/jasonmimick/nice-day-repo
  bin=${NICEDAY_BIN:-$HOME/.local/bin}

  case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) echo "niceday supports macOS and Linux only" >&2; exit 1 ;;
  esac
  case $(uname -m) in
    arm64|aarch64) arch=arm64 ;;
    x86_64|amd64) arch=amd64 ;;
    *) echo "unsupported processor: $(uname -m)" >&2; exit 1 ;;
  esac
  command -v git >/dev/null || { echo "niceday needs git" >&2; exit 1; }

  file=niceday-$os-$arch
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL "$repo/releases/latest/download/$file" -o "$tmp/$file"
  curl -fsSL "$repo/releases/latest/download/checksums.txt" -o "$tmp/checksums.txt"

  want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/checksums.txt")
  if command -v sha256sum >/dev/null; then
    got=$(sha256sum "$tmp/$file" | cut -d' ' -f1)
  else
    got=$(shasum -a 256 "$tmp/$file" | cut -d' ' -f1)
  fi
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "checksum does not match; nothing was installed" >&2
    exit 1
  fi

  mkdir -p "$bin"
  chmod 755 "$tmp/$file"
  mv "$tmp/$file" "$bin/niceday"
  echo "Installed $("$bin/niceday" version) to $bin/niceday"
  case ":$PATH:" in
    *":$bin:"*) ;;
    *) echo "$bin is not on your PATH. Run it as $bin/niceday, or add that folder to your PATH." ;;
  esac
}

main
