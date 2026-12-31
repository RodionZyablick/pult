#!/bin/sh
# Собирает и подписывает APK без Gradle, результат: web/pult.apk.
# BUILD_TOOLS: папка Android build-tools, PLATFORM: папка с android.jar,
# KEYSTORE и KEYPASS: ваш ключ подписи (в репозиторий его не добавляйте).
set -eu
cd "$(dirname "$0")"
rm -rf build && mkdir -p build/gen build/cls
"$BUILD_TOOLS/aapt2" compile --dir res -o build/res.zip
"$BUILD_TOOLS/aapt2" link -o build/a.apk -I "$PLATFORM/android.jar" --manifest AndroidManifest.xml --java build/gen build/res.zip
"${JAVAC:-javac}" -Xlint:-options -encoding UTF-8 -source 11 -target 11 -classpath "$PLATFORM/android.jar" -d build/cls $(find src build/gen -name '*.java')
"$BUILD_TOOLS/d8" --release --min-api 30 --lib "$PLATFORM/android.jar" --output build $(find build/cls -name '*.class')
(cd build && zip -q a.apk classes.dex)
"$BUILD_TOOLS/zipalign" -f 4 build/a.apk build/b.apk
"$BUILD_TOOLS/apksigner" sign --ks "$KEYSTORE" --ks-pass env:KEYPASS --out ../web/pult.apk build/b.apk
"$BUILD_TOOLS/apksigner" verify --verbose --print-certs ../web/pult.apk | grep -E 'Verified using v[23] |SHA-256 digest: ' | head -3
ls -l ../web/pult.apk
