# Xcode consumes every argument after -verify_arch as an architecture name.
verify_macos_arch() {
  local input=$1
  shift
  xcrun lipo "$input" -verify_arch "$@"
}
