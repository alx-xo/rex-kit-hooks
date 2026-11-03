#!/bin/sh
# Build locally, then let the executable safely manage Kit's hook registration.
set -eu
if ! command -v go >/dev/null 2>&1; then
  echo 'Go 1.22+ is required to install. Install Go, then rerun ./install.sh.' >&2
  exit 1
fi
case "$(uname -s)" in
  Darwin|Linux) ;;
  *) echo 'This installer supports macOS and Linux.' >&2; exit 1 ;;
esac
cd "$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
build_dir=$(mktemp -d "${TMPDIR:-/tmp}/rex-kit-hook.XXXXXX")
trap 'rm -rf "$build_dir"' EXIT HUP INT TERM
version=dev
# Archives and plain Go builds remain usable without Git metadata.
if [ -e .git ] && command -v git >/dev/null 2>&1; then
  version=$(git describe --tags --match 'v[0-9]*' --always --abbrev=12 2>/dev/null) || version=dev
  if [ -n "$(git status --porcelain --untracked-files=normal)" ]; then
    version="$version-dirty"
  fi
fi
GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$version" -o "$build_dir/rex-kit-hook" .
"$build_dir/rex-kit-hook" install "$@"
