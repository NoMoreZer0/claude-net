#!/bin/sh
# Installs the latest claude-net release for macOS or Linux:
#   curl -fsSL https://raw.githubusercontent.com/NoMoreZer0/claude-net/main/install.sh | sh
# It goes to ~/.local/bin; set CLAUDE_NET_BIN to choose another folder.
set -eu

fail() { echo "claude-net: $*" >&2; exit 1; }

main() {
	url=${CLAUDE_NET_URL:-https://github.com/NoMoreZer0/claude-net/releases/latest/download}
	bin=${CLAUDE_NET_BIN:-$HOME/.local/bin}

	case $(uname -s) in
		Darwin) os=darwin ;;
		Linux) os=linux ;;
		*) fail "only macOS and Linux are supported" ;;
	esac
	case $(uname -m) in
		arm64 | aarch64) arch=arm64 ;;
		x86_64 | amd64) arch=amd64 ;;
		*) fail "no download for $(uname -m); build it with Go instead" ;;
	esac
	file=claude-net_${os}_$arch.tar.gz

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	echo "Downloading $file"
	curl -fsSL "$url/$file" -o "$tmp/$file" || fail "download failed: $url/$file"
	curl -fsSL "$url/checksums.txt" -o "$tmp/checksums.txt" || fail "download failed: $url/checksums.txt"

	want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/checksums.txt")
	if command -v sha256sum >/dev/null; then
		got=$(sha256sum "$tmp/$file" | cut -d ' ' -f 1)
	else
		got=$(shasum -a 256 "$tmp/$file" | cut -d ' ' -f 1)
	fi
	[ -n "$want" ] && [ "$want" = "$got" ] || fail "the download is damaged (checksum mismatch); nothing was installed"

	tar -xzf "$tmp/$file" -C "$tmp" claude-net
	mkdir -p "$bin"
	# Moving it into place replaces an older version even while that one runs.
	cp "$tmp/claude-net" "$bin/.claude-net.new"
	chmod 755 "$bin/.claude-net.new"
	mv -f "$bin/.claude-net.new" "$bin/claude-net"
	echo "Installed $bin/claude-net"

	case ":$PATH:" in
		*":$bin:"*) echo "Run it in your project folder: claude-net" ;;
		*)
			rc=.profile
			case ${SHELL:-} in */zsh) rc=.zshrc ;; */bash) rc=.bashrc ;; esac
			echo
			echo "One more step: that folder is not on your PATH. Run this, then open a new terminal:"
			echo "  echo 'export PATH=\"$bin:\$PATH\"' >> ~/$rc"
			;;
	esac
}

main
