#!/bin/sh
# Собирает OpenH264 (Cisco, BSD) статически для Windows и Linux в third_party/.
# Нужны: curl, make, nasm, g++, g++-mingw-w64-x86-64-posix.
set -eu
V=2.6.0
cd "$(dirname "$0")"
mkdir -p third_party && cd third_party
[ -f openh264.tar.gz ] || curl -fsSL -o openh264.tar.gz "https://codeload.github.com/cisco/openh264/tar.gz/refs/tags/v$V"
echo "558544ad358283a7ab2930d69a9ceddf913f4a51ee9bf1bfb9e377322af81a69  openh264.tar.gz" | sha256sum -c -
build() { # имя, параметры make
  n=$1; shift
  rm -rf "src-$n" && mkdir "src-$n" && tar xzf openh264.tar.gz -C "src-$n" --strip-components=1
  make -C "src-$n" -j"$(nproc)" ARCH=x86_64 BUILDTYPE=Release "$@" libopenh264.a >"$n.log" 2>&1 || { tail -20 "$n.log"; exit 1; }
  mkdir -p "$n" include && cp "src-$n/libopenh264.a" "$n/" && cp src-"$n"/codec/api/wels/*.h include/ && cp "src-$n/LICENSE" LICENSE.openh264
  rm -rf "src-$n"
}
P=x86_64-w64-mingw32
build windows OS=mingw_nt CC=$P-gcc-posix CXX=$P-g++-posix AR=$P-ar
build linux OS=linux
ls -l windows linux
