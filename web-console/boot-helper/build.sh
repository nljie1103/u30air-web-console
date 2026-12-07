#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
: "${ANDROID_JAR:?Android platform android.jar}"
: "${ANDROID_BUILD_TOOLS:?Android SDK build-tools directory}"
: "${AWD_BOOT_KEYSTORE:?APK signing keystore path}"
: "${AWD_BOOT_KEY_PASSWORD:?APK signing key password}"
export AWD_BOOT_KEY_PASSWORD
out="$(pwd)/../build/boot-helper"
mkdir -p "$out/classes" "$out/dex"
javac --release 8 -classpath "$ANDROID_JAR" -d "$out/classes" src/org/jiuliu/awd/boot/*.java
"$ANDROID_BUILD_TOOLS/d8" --min-api 26 --lib "$ANDROID_JAR" --output "$out/dex" $(find "$out/classes" -name '*.class' -type f)
"$ANDROID_BUILD_TOOLS/aapt2" link -I "$ANDROID_JAR" --manifest AndroidManifest.xml -o "$out/unsigned.apk"
(cd "$out/dex" && zip -q -j "$out/unsigned.apk" classes.dex)
"$ANDROID_BUILD_TOOLS/zipalign" -f 4 "$out/unsigned.apk" "$out/aligned.apk"
"$ANDROID_BUILD_TOOLS/apksigner" sign --ks "$AWD_BOOT_KEYSTORE" --ks-key-alias awd-boot --ks-pass env:AWD_BOOT_KEY_PASSWORD --key-pass env:AWD_BOOT_KEY_PASSWORD --out "$out/awd-boot-helper.apk" "$out/aligned.apk"
"$ANDROID_BUILD_TOOLS/apksigner" verify --verbose "$out/awd-boot-helper.apk"
mkdir -p ../../installer/build
cp "$out/awd-boot-helper.apk" ../../installer/build/awd-boot-helper.apk
