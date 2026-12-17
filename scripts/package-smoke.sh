#!/usr/bin/env bash
# Run after release-smoke.sh has unpacked and exercised both architectures.
set -euo pipefail
test_script="$PWD/package/test/install.sh"
cd dist/release
sha256sum --check checksums.txt
smoke() {
  local platform=$1 image=$2 package=$3 expected_arch=$4
  echo "Testing $package on $image ($platform)"
  docker run --rm --platform "$platform" -v "$PWD:/artifacts:ro" -v "$test_script:/test.sh:ro" \
    "$image" bash /test.sh "$package" "$expected_arch"
  echo "Passed $package on $image ($platform)"
}

shopt -s nullglob
for arch in amd64 arm64; do
  deb=(finplan_*_linux_"$arch".deb)
  rpm=(finplan_*_linux_"$arch".rpm)
  if [[ ${#deb[@]} != 1 || ${#rpm[@]} != 1 ]]; then
    echo "Expected exactly one DEB and one RPM for linux/$arch" >&2
    exit 1
  fi
  for package in "${deb[0]}" "${rpm[0]}"; do
    grep -Fq "  $package" checksums.txt
  done
  [[ $(dpkg-deb -f "${deb[0]}" Architecture) == "$arch" ]]
  rpm_arch=x86_64
  if [[ $arch == arm64 ]]; then rpm_arch=aarch64; fi
  [[ $(rpm -qp --qf '%{ARCH}' "${rpm[0]}") == "$rpm_arch" ]]
  binary="context/linux_$arch/finplan"
  dpkg-deb --fsys-tarfile "${deb[0]}" | tar -xOf - ./usr/bin/finplan | cmp "$binary" -
  rpm2cpio "${rpm[0]}" | cpio --quiet -i --to-stdout ./usr/bin/finplan | cmp "$binary" -

  # Use the same QEMU registration as release-smoke.sh on non-native runners.
  smoke "linux/$arch" debian:bookworm-slim "${deb[0]}" "$arch"
  smoke "linux/$arch" fedora:44 "${rpm[0]}" "$rpm_arch"
done
