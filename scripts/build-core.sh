#!/bin/sh
# Builds libscr01tray.a, the Go core, for the platform Xcode is building:
# build/core/<platform>/libscr01tray.a, with every arch in ARCHS. Xcode runs this
# before compiling; Go's build cache keeps a rebuild with no changes quick.
#
# Outside Xcode: PLATFORM_NAME=macosx ARCHS="arm64 x86_64" scripts/build-core.sh
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
platform=${PLATFORM_NAME:-macosx}
archs=${ARCHS:-$(uname -m)}
version=${MARKETING_VERSION:-dev}
out="$root/build/core/$platform"

# Xcode's environment has no Homebrew in PATH.
PATH="/opt/homebrew/bin:/usr/local/bin:$HOME/go/bin:$PATH"
export PATH
if ! command -v go >/dev/null 2>&1; then
	echo "error: Go is needed to build libscr01tray: brew install go" >&2
	exit 1
fi

case $platform in
macosx)
	goos=darwin
	min="-mmacosx-version-min=${MACOSX_DEPLOYMENT_TARGET:-14.0}"
	;;
iphoneos)
	goos=ios
	min="-miphoneos-version-min=${IPHONEOS_DEPLOYMENT_TARGET:-17.0}"
	;;
iphonesimulator)
	goos=ios
	min="-mios-simulator-version-min=${IPHONEOS_DEPLOYMENT_TARGET:-17.0}"
	;;
*)
	echo "error: no Go core for $platform" >&2
	exit 1
	;;
esac

sdk=$(xcrun --sdk "$platform" --show-sdk-path)
cc=$(xcrun --sdk "$platform" -f clang)
mkdir -p "$out"

slices=""
for arch in $archs; do
	case $arch in
	arm64) goarch=arm64 ;;
	x86_64) goarch=amd64 ;;
	*) continue ;;
	esac
	flags="-arch $arch -isysroot $sdk $min"
	GOOS=$goos GOARCH=$goarch CGO_ENABLED=1 CC="$cc" CGO_CFLAGS="$flags" CGO_LDFLAGS="$flags" \
		go build -C "$root" -tags client -buildmode=c-archive -trimpath \
		-ldflags "-s -w -X github.com/Alex4386/scr01tray/internal/buildinfo.Version=$version" \
		-o "$out/libscr01tray-$arch.a" ./cmd/libscr01tray
	slices="$slices $out/libscr01tray-$arch.a"
done

# Go writes its own header next to each slice; cmd/libscr01tray/include/scr01tray.h is the one used.
rm -f "$out"/libscr01tray-*.h
# shellcheck disable=SC2086
lipo -create $slices -output "$out/libscr01tray.a.tmp"
mv "$out/libscr01tray.a.tmp" "$out/libscr01tray.a"
