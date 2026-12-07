#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"
: "${ANDROID_JAR:?Android platform android.jar}"
: "${ANDROID_BUILD_TOOLS:?Android SDK build-tools directory}"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/classes" "$tmp/dex"
javac --release 8 -classpath "$ANDROID_JAR" -d "$tmp/classes" src/org/jiuliu/awd/boot/*.java
"$ANDROID_BUILD_TOOLS/d8" --min-api 26 --lib "$ANDROID_JAR" --output "$tmp/dex" $(find "$tmp/classes" -name '*.class' -type f)
"$ANDROID_BUILD_TOOLS/aapt2" link -I "$ANDROID_JAR" --manifest AndroidManifest.xml -o "$tmp/unsigned.apk"
"$ANDROID_BUILD_TOOLS/apksigner" verify --print-certs awd-boot-helper.apk > "$tmp/certs"
grep -Fx 'Signer #1 certificate SHA-256 digest: 0fc726d815185d06fdc229e2fb90298f07296d0edf41507f6fc439ed8ca34fbd' "$tmp/certs"
python3 - "$tmp/unsigned.apk" "$tmp/dex/classes.dex" awd-boot-helper.apk <<'PY'
import sys,zipfile,pathlib
with zipfile.ZipFile(sys.argv[1]) as rebuilt, zipfile.ZipFile(sys.argv[3]) as signed:
    expected=set(rebuilt.namelist())|{"classes.dex"}
    actual={n for n in signed.namelist() if not n.startswith("META-INF/")}
    assert expected==actual,(expected,actual)
    for name in rebuilt.namelist():
        assert rebuilt.read(name)==signed.read(name),name
    assert pathlib.Path(sys.argv[2]).read_bytes()==signed.read("classes.dex"),"classes.dex differs"
print("Signed boot helper payload matches sources")
PY
