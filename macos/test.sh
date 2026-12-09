#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/.."
mkdir -p "$PWD/.tmp/codex-quota-macos"
stage=$(mktemp -d "$PWD/.tmp/codex-quota-macos/test.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
swiftc -enable-bare-slash-regex macos/Quota.swift macos/OCRProcess.swift macos/PopupQuota.swift \
    macos/FooterPlacement.swift macos/ocr/main.swift -o "$stage/CodexQuotaOCR"
swiftc -enable-bare-slash-regex macos/Quota.swift macos/SessionQuota.swift macos/QuotaRefreshCache.swift macos/PopupQuota.swift \
    macos/FooterPlacement.swift macos/CaptureSchedule.swift macos/DisplayOptions.swift macos/OCRProcess.swift macos/DesktopReader.swift \
    macos/tests/main.swift -o "$stage/test"
QUOTA_TEST_DIR="$stage" "$stage/test" "$@"
