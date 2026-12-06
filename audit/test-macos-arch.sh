#!/usr/bin/env bash
set -euo pipefail
. "$(dirname "$0")/../scripts/macos-arch.sh"

xcrun() {
  [[ "$#" == "$((3 + ${#architectures[@]}))" && "$1" == lipo && "$2" == "$fixture" && "$3" == -verify_arch ]]
  shift 3
  for expected in "${architectures[@]}"; do
    [[ "$1" == "$expected" ]]
    shift
  done
}

RANDOM=24103
for (( fixture_index=0; fixture_index<48; fixture_index++ )); do
  fixture="/tmp/符号 $RANDOM's audio $fixture_index/runtime $RANDOM.dylib"
  case $((RANDOM % 3)) in
    0) architectures=(arm64) ;;
    1) architectures=(x86_64) ;;
    *) architectures=(arm64 x86_64) ;;
  esac
  verify_macos_arch "$fixture" "${architectures[@]}"
done
printf '48 macOS architecture argument fixtures passed.\n'
