#!/bin/sh
# Builds the release downloads into dist/.
set -eu
rm -rf dist
mkdir dist
for t in darwin_arm64 darwin_amd64 linux_arm64 linux_amd64; do
	mkdir "dist/$t"
	CGO_ENABLED=0 GOOS=${t%_*} GOARCH=${t#*_} go build -trimpath -ldflags="-s -w" -o "dist/$t/claude-net" .
	cp LICENSE "dist/$t/"
	tar -czf "dist/claude-net_$t.tar.gz" -C "dist/$t" claude-net LICENSE
	rm -r "dist/$t"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi >checksums.txt
