#!/bin/sh
# Builds the plugin into ./idaten-idaten-app: the page, the interface and the server part. Needs Docker.
set -eu
cd "$(dirname "$0")/.."
root=$PWD out=$PWD/grafana/idaten-idaten-app
rm -rf "$out" && mkdir -p "$out"
node() { docker run --rm -v "$root:/src" -w "/src/$1" node:24 sh -c "$2"; }
node web "npm ci --silent && npx vite build -c vite.grafana.config.ts"
node grafana/page "npm install --silent && npm run build"
docker run --rm -v "$root:/src" -v idaten-go:/go -w /src/grafana -e CGO_ENABLED=0 -e GOFLAGS=-mod=mod -e GOFIPS140=v1.0.0 golang:1.27 \
  sh -c "mkdir -p ../web/dist && go mod tidy && go build -buildvcs=false -trimpath -ldflags='-s -w' -o idaten-idaten-app/gpx_idaten_linux_amd64 ."
cp grafana/page/plugin.json grafana/page/logo.svg grafana/page/module.js "$out/"
cp -r web/dist-grafana "$out/idaten"
ls -la "$out"
echo PLUGIN-BUILT
