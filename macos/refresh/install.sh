#!/bin/bash
set -euo pipefail
cd "$(dirname "$0")/../.."

start_window=false
if [[ ${1:-} == --start-window ]]; then
    start_window=true
    shift
fi
if [[ $# -gt 1 ]]; then
    printf '%s\n' 'Usage: install.sh [--start-window] [absolute Codex executable path]' >&2
    exit 64
fi
codex=${1:-$(command -v codex || true)}
if [[ -z $codex ]]; then
    codex=/Applications/ChatGPT.app/Contents/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex
fi
if [[ $codex != /* || ! -x $codex ]]; then
    printf '%s\n' 'Pass the absolute path to an installed Codex executable.' >&2
    exit 1
fi

label=com.snailmai.codex-quota-refresh
domain="gui/$(id -u)"
service="$domain/$label"
support="$HOME/Library/Application Support/Codex Quota"
agents="$HOME/Library/LaunchAgents"
plist="$agents/$label.plist"
helper="$support/QuotaRefresh"
umask 077
mkdir -p .tmp/quota-launchd
stage=$(mktemp -d "$PWD/.tmp/quota-launchd/install.XXXXXXXX")
trap 'rm -rf "$stage"' EXIT
swiftc -O -enable-bare-slash-regex -target arm64-apple-macos14.0 \
    macos/Quota.swift macos/SessionQuota.swift macos/QuotaRefreshCache.swift macos/refresh/main.swift \
    -o "$stage/QuotaRefresh"

config="$stage/$label.plist"
/usr/bin/plutil -create xml1 "$config"
/usr/bin/plutil -insert Label -string "$label" "$config"
/usr/bin/plutil -insert ProgramArguments -array "$config"
/usr/bin/plutil -insert ProgramArguments -string "$helper" -append "$config"
/usr/bin/plutil -insert ProgramArguments -string "$codex" -append "$config"
if $start_window; then
    /usr/bin/plutil -insert ProgramArguments -string --start-window -append "$config"
fi
/usr/bin/plutil -insert ProcessType -string Background "$config"
/usr/bin/plutil -insert StartCalendarInterval -array "$config"
for hour in 0 5 10 15 20; do
    /usr/bin/plutil -insert StartCalendarInterval -json "{\"Hour\":$hour,\"Minute\":0}" -append "$config"
done
if [[ -n ${CODEX_HOME:-} ]]; then
    /usr/bin/plutil -insert EnvironmentVariables -dictionary "$config"
    /usr/bin/plutil -insert EnvironmentVariables.CODEX_HOME -string "$CODEX_HOME" "$config"
fi
/usr/bin/plutil -lint "$config"

mkdir -p "$support" "$agents"
if cmp -s "$plist" "$config"; then
    mv -f "$stage/QuotaRefresh" "$helper"
    /bin/launchctl enable "$service"
    if ! /bin/launchctl print "$service" >/dev/null 2>&1; then
        /bin/launchctl bootstrap "$domain" "$plist"
    fi
else
    if [[ -e $plist ]]; then
        if [[ $(/usr/bin/plutil -extract Label raw "$plist") != "$label" ||
              $(/usr/bin/plutil -extract ProgramArguments.0 raw "$plist") != "$helper" ]]; then
            printf 'Existing file does not belong to the Codex Quota updater: %s\n' "$plist" >&2
            exit 1
        fi
        cp -p "$plist" "$stage/previous.plist"
    fi
    if [[ -e $helper ]]; then cp -p "$helper" "$stage/previous-helper"; fi
    was_loaded=false
    if /bin/launchctl print "$service" >/dev/null 2>&1; then
        /bin/launchctl bootout "$service"
        was_loaded=true
    fi
    if ! { mv -f "$stage/QuotaRefresh" "$helper" && install -m 600 "$config" "$plist" &&
           /bin/launchctl enable "$service" && /bin/launchctl bootstrap "$domain" "$plist"; }; then
        if [[ -e $stage/previous-helper ]]; then mv -f "$stage/previous-helper" "$helper"; fi
        if [[ -e $stage/previous.plist ]]; then
            mv -f "$stage/previous.plist" "$plist"
            if $was_loaded; then /bin/launchctl bootstrap "$domain" "$plist"; fi
        else
            rm -f "$plist"
        fi
        exit 1
    fi
fi
printf '%s\n' "$plist"
