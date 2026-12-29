#!/bin/sh
# Builds the plugin into dist/. Needs Go, and Node with npm.
set -eu
cd "$(dirname "$0")"
id=com.jaredpricedev.upgrades
version=$(sed -n 's/^  "version": "\(.*\)",$/\1/p' plugin.json)
rm -rf dist server/dist webapp/dist
for arch in amd64 arm64; do
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch GOFIPS140=v1.0.0 go build -trimpath -ldflags "-s -w" -o server/dist/plugin-linux-$arch ./server
done
(cd webapp && { [ -d node_modules ] || npm ci; } && npm run build)
mkdir -p dist/$id/server/dist dist/$id/webapp/dist
cp plugin.json dist/$id/
cp server/dist/* dist/$id/server/dist/
cp webapp/dist/main.js dist/$id/webapp/dist/
tar -C dist -czf dist/$id-$version.tar.gz $id
rm -r dist/$id
echo "dist/$id-$version.tar.gz"
