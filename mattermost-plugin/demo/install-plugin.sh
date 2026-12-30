#!/bin/sh
set -eu
dir=$(cd "$(dirname "$0")" && pwd)
exec python3 "$dir/install_plugin.py" "$@"
