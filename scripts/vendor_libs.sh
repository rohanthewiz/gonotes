#!/bin/bash
# Vendor the browser libraries the note view needs into web/static/vendor, so
# the page renders the same everywhere and works offline (N-072).
#
# They used to load from jsdelivr, two of them unpinned: "npm/marked" served
# whatever release last had marked.min.js at its root (15.0.12 when this was
# written, while npm's latest was 18.x), and "mermaid@11" followed every 11.x
# release. An upstream release changed every install without a rebuild, and
# with no network the preview silently stopped rendering.
#
# The files are embedded into the binary (web/static/static.go) and linked by
# content hash (static.URL), so re-run this and rebuild to change a version.
# Like scripts/vendor_monaco.sh it needs only curl and tar.
#
# Versions:
#   marked     15.0.12  what the unpinned CDN URL served; renderer API used
#                       in app.js (token objects) matches it
#   dompurify  3.5.0    newest 3.x; was 3.0.6, which predates several
#                       sanitizer-bypass fixes, and 3.x keeps the same API
#   highlight  11.9.0   unchanged; the languages the page loaded, plus the
#                       two themes it switches between
#   mermaid    11.17.2  what "mermaid@11" served

set -euo pipefail

MARKED_VERSION="15.0.12"
DOMPURIFY_VERSION="3.5.0"
HLJS_VERSION="11.9.0"
MERMAID_VERSION="11.17.2"
HLJS_LANGUAGES="go python bash sql"

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
VENDOR="$SCRIPT_DIR/../web/static/vendor"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

# fetch <npm name> <version> <dir name>: unpack the package into $TMP_DIR/<dir name>
fetch() {
  local name=$1 version=$2 dir=$3 base
  base=$(basename "$name")
  echo "Downloading $name@$version..."
  curl -fsSL "https://registry.npmjs.org/$name/-/$base-$version.tgz" -o "$TMP_DIR/$dir.tgz"
  mkdir -p "$TMP_DIR/$dir"
  tar -xzf "$TMP_DIR/$dir.tgz" -C "$TMP_DIR/$dir"
}

# install <dir name> <version>: replace the vendored copy wholesale, so removed
# files don't linger, and record the version and license beside it.
install_start() {
  rm -rf "${VENDOR:?}/$1"
  mkdir -p "$VENDOR/$1"
  echo "$2" > "$VENDOR/$1/VERSION"
}

fetch marked "$MARKED_VERSION" marked
install_start marked "$MARKED_VERSION"
cp "$TMP_DIR/marked/package/marked.min.js" "$TMP_DIR/marked/package/LICENSE.md" "$VENDOR/marked/" 2>/dev/null ||
  cp "$TMP_DIR/marked/package/marked.min.js" "$TMP_DIR/marked/package/LICENSE" "$VENDOR/marked/"

fetch dompurify "$DOMPURIFY_VERSION" dompurify
install_start dompurify "$DOMPURIFY_VERSION"
cp "$TMP_DIR/dompurify/package/dist/purify.min.js" "$TMP_DIR/dompurify/package/LICENSE" "$VENDOR/dompurify/"

fetch @highlightjs/cdn-assets "$HLJS_VERSION" highlight
install_start highlight "$HLJS_VERSION"
cp "$TMP_DIR/highlight/package/highlight.min.js" "$TMP_DIR/highlight/package/LICENSE" "$VENDOR/highlight/"
mkdir -p "$VENDOR/highlight/languages" "$VENDOR/highlight/styles"
for lang in $HLJS_LANGUAGES; do
  cp "$TMP_DIR/highlight/package/languages/$lang.min.js" "$VENDOR/highlight/languages/"
done
cp "$TMP_DIR/highlight/package/styles/github.min.css" "$TMP_DIR/highlight/package/styles/github-dark.min.css" \
  "$VENDOR/highlight/styles/"

fetch mermaid "$MERMAID_VERSION" mermaid
install_start mermaid "$MERMAID_VERSION"
cp "$TMP_DIR/mermaid/package/dist/mermaid.min.js" "$TMP_DIR/mermaid/package/LICENSE" "$VENDOR/mermaid/"

echo "Vendored into $VENDOR:"
du -sh "$VENDOR"/marked "$VENDOR"/dompurify "$VENDOR"/highlight "$VENDOR"/mermaid
