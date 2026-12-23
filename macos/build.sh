#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."

version=$(<VERSION)
[[ $version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
installed="$PWD/dist/Codex Quota.app"
output="${CODEX_QUOTA_BUILD_OUTPUT:-$installed}"
signing_identity=${CODEX_QUOTA_SIGNING_IDENTITY:-}
if [[ -z $signing_identity ]]; then
    signing_identity=$(security find-identity -v -p codesigning |
        awk -F '"' '$2 == "Codex Quota Local Signing" { split($1, fields, " "); print fields[2] }')
    if [[ $signing_identity == *$'\n'* ]]; then
        printf '%s\n' 'Multiple local signing certificates found. Set CODEX_QUOTA_SIGNING_IDENTITY to the intended certificate hash.' >&2
        exit 1
    fi
    if [[ -z $signing_identity ]]; then
        if [[ -d $installed ]] && codesign -dvv "$installed" 2>&1 | grep '^Authority=' >/dev/null; then
            printf '%s\n' 'The current bundle uses a signing certificate. Set CODEX_QUOTA_SIGNING_IDENTITY or restore the local certificate before rebuilding.' >&2
            exit 1
        fi
        signing_identity=-
    fi
fi
mkdir -p "$PWD/.tmp/codex-quota-macos" "$(dirname "$output")"
stage=$(mktemp -d "$PWD/.tmp/codex-quota-macos/build.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT

app="$stage/Codex Quota.app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Helpers"
(cd native && CGO_ENABLED=1 GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=14.0 go build -trimpath -ldflags '-s -w' -o "$app/Contents/Helpers/QuotaUsage" ./usage)
mkdir -p "$app/Contents/Resources"
cp native/usage/LICENSE-compress.txt "$app/Contents/Resources/"
codesign --force --sign "$signing_identity" --timestamp=none "$app/Contents/Helpers/QuotaUsage"
swiftc -O -target arm64-apple-macos14.0 macos/UsageWindow.swift macos/usage/main.swift \
    -o "$app/Contents/Helpers/QuotaAnalysis"
codesign --force --sign "$signing_identity" --timestamp=none "$app/Contents/Helpers/QuotaAnalysis"
sed "s/@VERSION@/$version/g" macos/Info.plist > "$app/Contents/Info.plist"
swiftc -O -enable-bare-slash-regex -target arm64-apple-macos14.0 \
    macos/Quota.swift macos/SessionQuota.swift macos/QuotaRefreshCache.swift macos/DesktopReader.swift macos/PopupCapture.swift \
    macos/CaptureSchedule.swift macos/DisplayOptions.swift macos/OCRProcess.swift macos/main.swift \
    -o "$app/Contents/MacOS/CodexQuota"
swiftc -O -enable-bare-slash-regex -target arm64-apple-macos14.0 \
    macos/Quota.swift macos/OCRProcess.swift macos/PopupQuota.swift macos/FooterPlacement.swift macos/ocr/main.swift \
    -o "$app/Contents/Helpers/CodexQuotaOCR"
codesign --force --sign "$signing_identity" --timestamp=none "$app/Contents/Helpers/CodexQuotaOCR"
codesign --force --sign "$signing_identity" --timestamp=none "$app"
codesign --verify --deep --strict "$app"
# Rebuilding an identical bundle preserves its existing path and signature.
if [[ -d $output ]] && diff -qr "$app" "$output" >/dev/null; then
    printf '%s\n' "$output"
    exit
fi
if [[ -e $output ]]; then
    backup=$(mktemp -d "$PWD/.tmp/codex-quota-macos/previous.XXXXXXXX")
    mv "$output" "$backup/"
    if ! mv "$app" "$output"; then
        mv "$backup/Codex Quota.app" "$output"
        exit 1
    fi
else
    mv "$app" "$output"
fi
printf '%s\n' "$output"
