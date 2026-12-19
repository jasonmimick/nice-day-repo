#!/bin/sh
# Sets the version, URLs and sha256 values in niceday.rb from a release's
# checksums.txt. Run after the release workflow has published the tag.
#
#   sh packaging/homebrew/update.sh 0.2.0            # downloads checksums.txt
#   sh packaging/homebrew/update.sh 0.2.0 sums.txt   # uses a local copy
#
# Then copy niceday.rb to jasonmimick/homebrew-tap as Formula/niceday.rb.
set -eu

[ $# -ge 1 ] || { echo "usage: $0 <version> [checksums.txt]" >&2; exit 2; }
v=${1#v}
case $v in
  *[!0-9A-Za-z.-]*|'') echo "bad version: $1" >&2; exit 2 ;;
esac
here=$(cd "$(dirname "$0")" && pwd)
formula=$here/niceday.rb
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ $# -ge 2 ]; then
  cp "$2" "$tmp/checksums.txt"
else
  curl -fsSL "https://github.com/jasonmimick/nice-day-repo/releases/download/v$v/checksums.txt" \
    -o "$tmp/checksums.txt"
fi

cp "$formula" "$tmp/niceday.rb"
sed -e "s/^  version \"[^\"]*\"/  version \"$v\"/" \
    -e "s#/releases/download/v[^/]*/#/releases/download/v$v/#" \
    "$tmp/niceday.rb" > "$tmp/next.rb"
mv "$tmp/next.rb" "$tmp/niceday.rb"

for f in niceday-darwin-arm64 niceday-darwin-amd64 niceday-linux-arm64 niceday-linux-amd64; do
  h=$(awk -v f="$f" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")
  case $h in
    *[!0-9a-f]*) echo "bad or duplicate sha256 for $f in checksums.txt; formula unchanged" >&2; exit 1 ;;
    ????????????????????????????????????????????????????????????????) ;;
    *) echo "no sha256 for $f in checksums.txt; formula unchanged" >&2; exit 1 ;;
  esac
  sed -e "s/sha256 \"[0-9a-f]*\" # $f\$/sha256 \"$h\" # $f/" "$tmp/niceday.rb" > "$tmp/next.rb"
  mv "$tmp/next.rb" "$tmp/niceday.rb"
done

if grep -q 'sha256 "0\{64\}"' "$tmp/niceday.rb"; then
  echo "a sha256 is still the placeholder; formula unchanged" >&2
  exit 1
fi
cp "$tmp/niceday.rb" "$formula"
echo "Updated $formula to v$v"
