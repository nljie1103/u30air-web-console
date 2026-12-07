#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
SERIAL="${1:-}"
IP="${2:-}"
PORT="${3:-8765}"
[[ "$PORT" =~ ^[0-9]{1,5}$ ]] || { echo "Invalid web port"; exit 1; }
PORT=$((10#$PORT))
(( PORT >= 1024 && PORT <= 65535 )) || { echo "Invalid web port"; exit 1; }
private_ipv4() {
  local a b c d
  [[ "$1" =~ ^(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})$ ]] || return 1
  IFS=. read -r a b c d <<< "$1"
  (( a<=255 && b<=255 && c<=255 && d<=255 )) || return 1
  (( a==10 || (a==192 && b==168) || (a==172 && b>=16 && b<=31) ))
}
if [[ -n "$IP" ]]; then private_ipv4 "$IP" || { echo "Invalid private IPv4"; exit 1; }; fi
VER="$(cat VERSION)"
[[ "$VER" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Invalid VERSION"; exit 1; }
command -v adb >/dev/null || { echo "ADB is not installed"; exit 1; }
echo "ADB device list:"
adb devices -l
if [[ -z "$SERIAL" ]]; then
  DEVICES=()
  while IFS= read -r device; do DEVICES+=("$device"); done < <(adb devices | awk '$2=="device" {print $1}')
  if [[ ${#DEVICES[@]} -ne 1 ]]; then echo "Pass the ADB serial as the first argument"; exit 1; fi
  SERIAL="${DEVICES[0]}"
fi
[[ "$(adb -s "$SERIAL" get-state | tr -d '\r')" == "device" ]] || { echo "ADB target unavailable"; exit 1; }
[[ "$(adb -s "$SERIAL" shell getprop ro.product.cpu.abi | tr -d '\r')" == "arm64-v8a" ]] || { echo "ARM64 is required"; exit 1; }
if [[ -z "$IP" ]]; then
  echo "Device LAN IPv4 addresses:"
  adb -s "$SERIAL" shell ip -o -4 addr show || true
  read -rp "Enter the device's private LAN IPv4 address: " IP
fi
private_ipv4 "$IP" || { echo "A private LAN IPv4 is required"; exit 1; }
ASSIGNED="$(adb -s "$SERIAL" shell ip -o -4 addr show | tr -d '\r')"
awk -v ip="$IP" '{split($4,a,"/");if ($3=="inet" && a[1]==ip) found=1} END{exit !found}' <<< "$ASSIGNED" || { echo "IP is not assigned to device"; exit 1; }
BASE=/data/local/tmp/android-web-desktop
CURRENT="$(adb -s "$SERIAL" shell readlink "$BASE/current" 2>/dev/null | tr -d '\r' || true)"
if [[ "$CURRENT" == "releases/$VER/desktopd" ]]; then
  echo "Same version is already installed; use the Windows Manager for a safe reinstall."
  exit 1
fi
STAGE="$(adb -s "$SERIAL" shell mktemp -d /data/local/tmp/.awd-job-XXXXXXXXXXXX | tr -d '\r')"
[[ "$STAGE" =~ ^/data/local/tmp/[.]awd-job-[A-Za-z0-9]{8,64}$ ]] || { echo "Invalid private job directory"; exit 1; }
LOCAL_REQUEST="$(mktemp)"
SUBMITTED=0
cleanup() {
  rm -f "$LOCAL_REQUEST"
  if [[ "$SUBMITTED" == 0 ]] || adb -s "$SERIAL" shell test -f "$STAGE/result.json"; then
    adb -s "$SERIAL" shell rm -rf "$STAGE" >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT
printf '{"operation":"deploy","version":"%s","address":"%s:%s"}\n' "$VER" "$IP" "$PORT" > "$LOCAL_REQUEST"
adb -s "$SERIAL" push desktopd "$STAGE/desktopd"
adb -s "$SERIAL" push installer/start.sh "$STAGE/start.sh"
adb -s "$SERIAL" push installer/stop.sh "$STAGE/stop.sh"
adb -s "$SERIAL" push "$LOCAL_REQUEST" "$STAGE/request.json"
adb -s "$SERIAL" shell chmod 700 "$STAGE/desktopd"
adb -s "$SERIAL" shell chmod 600 "$STAGE/request.json"
SUBMITTED=1
adb -s "$SERIAL" shell "$STAGE/desktopd" -submit-job "$STAGE" -state-dir "$BASE"
if ! adb -s "$SERIAL" shell "$STAGE/desktopd" -wait-job "$STAGE" -state-dir "$BASE"; then
  echo "Deployment failed or result unknown. If not completed, inspect $STAGE/result.json; do not repeat blindly." >&2
  exit 1
fi
echo "Web console: http://$IP:$PORT"
echo "Existing login settings preserved. For a first installation, read password.txt using authorized ADB."
