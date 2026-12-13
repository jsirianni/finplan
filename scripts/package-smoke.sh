#!/usr/bin/env bash
# Run after release-smoke.sh has unpacked and exercised both architectures.
set -euo pipefail
test_script="$PWD/package/test/install.sh"
cd dist/release
sha256sum --check checksums.txt
shopt -s nullglob
for arch in amd64 arm64; do
  deb=(finplan_*_linux_"$arch".deb)
  rpm=(finplan_*_linux_"$arch".rpm)
  [[ ${#deb[@]} == 1 && ${#rpm[@]} == 1 ]]
  for package in "$deb" "$rpm"; do
    grep -Fq "  $package" checksums.txt
  done
  [[ $(dpkg-deb -f "$deb" Architecture) == "$arch" ]]
  rpm_arch=x86_64
  if [[ $arch == arm64 ]]; then rpm_arch=aarch64; fi
  [[ $(rpm -qp --qf '%{ARCH}' "$rpm") == "$rpm_arch" ]]
  binary="context/linux_$arch/finplan"
  dpkg-deb --fsys-tarfile "$deb" | tar -xOf - ./usr/bin/finplan | cmp "$binary" -
  rpm2cpio "$rpm" | cpio --quiet -i --to-stdout ./usr/bin/finplan | cmp "$binary" -
done

# Install both formats natively. The ARM binaries above have already run under QEMU.
for image in debian:bookworm-slim fedora:44; do
  docker run --rm -v "$PWD:/artifacts:ro" -v "$test_script:/test.sh:ro" "$image" bash /test.sh
done
