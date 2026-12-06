#!/usr/bin/env bash
set -euo pipefail
. "$(dirname "$0")/macos-arch.sh"
cd "$(dirname "$0")/.."

if [[ $(uname -s) != Darwin ]]; then
  printf 'Building and packaging the macOS release requires a macOS host with Xcode command line tools.\n' >&2
  exit 1
fi

release_dir=${1:-build/release}
build_stamp=${2:-"$(TZ=Asia/Shanghai date +%Y%m%d-%H%M%S)-local"}
[[ "$build_stamp" =~ ^[0-9]{8}-[0-9]{6}-(r[0-9]+|local)$ ]] || {
  printf 'Build stamp must be YYYYMMDD-HHMMSS-rN or YYYYMMDD-HHMMSS-local.\n' >&2
  exit 1
}
mkdir -p "$release_dir"
release_dir=$(cd "$release_dir" && pwd)
work=$(mktemp -d "${TMPDIR:-/tmp}/ci-trainer-macos.XXXXXXXX")
trap 'rm -rf "$work"' EXIT

native_module=github.com/k2-fsa/sherpa-onnx-go-macos
go mod download "$native_module"
module_dir=$(go list -m -f '{{.Dir}}' "$native_module")
module_root=$(cd "$module_dir" && pwd -P)
arm_lib="$module_root/lib/aarch64-apple-darwin"
intel_lib="$module_root/lib/x86_64-apple-darwin"
dylibs=(libsherpa-onnx-c-api.dylib libonnxruntime.dylib)
for library in "${dylibs[@]}"; do
  verify_macos_arch "$arm_lib/$library" arm64
  verify_macos_arch "$intel_lib/$library" x86_64
done

# Runtime Wails binding still happens from options.App.Bind.
CGO_ENABLED=1 MACOSX_DEPLOYMENT_TARGET=12.0 \
  CGO_LDFLAGS="${CGO_LDFLAGS:+$CGO_LDFLAGS }-Wl,-headerpad_max_install_names" \
  wails build -platform darwin/universal -nosyncgomod -skipbindings -m

# Start with only the generated bundle files needed at runtime. A previous local
# build may have unrelated files in the Wails output directory.
app_name=$(node -p 'require("./wails.json").name')
original="build/bin/$app_name.app/Contents"
executable_name=$(/usr/libexec/PlistBuddy -c 'Print :CFBundleExecutable' "$original/Info.plist")
stage="$work/dmg"
bundle="$stage/$app_name.app"
contents="$bundle/Contents"
frameworks="$contents/Frameworks"
executable="$contents/MacOS/$executable_name"
mkdir -p "$frameworks" "$contents/MacOS" "$contents/Resources"
cp "$original/Info.plist" "$contents/"
cp "$original/Resources/iconfile.icns" "$contents/Resources/"
cp "$module_root/LICENSE" "$contents/Resources/Sherpa-ONNX-LICENSE"
plutil -lint "$contents/Info.plist"

list_rpaths() {
  xcrun otool -l "$1" | awk '
    $1 == "cmd" { rpath = ($2 == "LC_RPATH") }
    rpath && $1 == "path" {
      sub(/^[[:space:]]*path[[:space:]]+/, "")
      sub(/[[:space:]]+\(offset [0-9]+\)$/, "")
      print
      rpath = 0
    }'
}

# Each slice links against a different module-cache directory. Rewrite the
# slices separately before joining them and signing the finished bundle.
framework_rpath='@executable_path/../Frameworks'
for arch in arm64 x86_64; do
  slice="$work/app-$arch"
  xcrun lipo "$original/MacOS/$executable_name" -thin "$arch" -output "$slice"
  paths=$(list_rpaths "$slice")
  while IFS= read -r path; do
    if [[ "$path" == "$module_dir"/lib/* || "$path" == "$module_root"/lib/* ]]; then
      xcrun install_name_tool -delete_rpath "$path" "$slice"
    fi
  done <<< "$paths"
  if ! grep -Fxq "$framework_rpath" <<< "$paths"; then
    xcrun install_name_tool -add_rpath "$framework_rpath" "$slice"
  fi
  list_rpaths "$slice" | grep -Fxq "$framework_rpath"
  xcrun otool -L "$slice" | grep -Fq '@rpath/libsherpa-onnx-c-api.dylib'
done
xcrun lipo -create "$work/app-arm64" "$work/app-x86_64" -output "$executable"
chmod 755 "$executable"
verify_macos_arch "$executable" arm64 x86_64

signing_identity=${MACOS_CODESIGN_IDENTITY:--}
sign_flags=(--timestamp=none)
if [[ "$signing_identity" != '-' ]]; then
  sign_flags=(--timestamp --options runtime)
fi
for library in "${dylibs[@]}"; do
  target="$frameworks/$library"
  xcrun lipo -create "$arm_lib/$library" "$intel_lib/$library" -output "$target"
  verify_macos_arch "$target" arm64 x86_64
  codesign --force --sign "$signing_identity" "${sign_flags[@]}" "$target"
done
codesign --force --sign "$signing_identity" "${sign_flags[@]}" \
  --entitlements build/darwin/entitlements.plist "$bundle"
codesign --verify --strict --deep "$bundle"

zip="CI_EXP_plus-$build_stamp-macos-universal-portable.zip"
dmg="CI_EXP_plus-$build_stamp-macos-universal-installer.dmg"
ditto -c -k --sequesterRsrc --keepParent "$bundle" "$work/$zip"
ln -s /Applications "$stage/Applications"
hdiutil create -volname "$app_name" -srcfolder "$stage" -format UDZO "$work/$dmg"
hdiutil verify "$work/$dmg"
mv -f "$work/$zip" "$work/$dmg" "$release_dir/"
printf '%s\n' "$release_dir/$zip" "$release_dir/$dmg"
