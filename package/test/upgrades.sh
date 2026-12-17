#!/usr/bin/env bash
# Generate two isolated snapshots from one compatible source tree. Keep real
# package scripts, dependencies and conffile flags from the release recipe.
set -euo pipefail
out=dist/upgrade-fixtures
mkdir -p "$out"
for version in 0.0.1 0.0.2; do
  dir=$out/$version
  # The fixture build ID lets us identify the running executable by hash.
  sed -e "s|^dist: .*|dist: $dir|" \
      -e 's/goarch: .*/goarch: [amd64]/' \
      -e "s|-s -w|-s -w -buildid=fixture-$version|" \
      -e "s|src: package/config.yaml|src: $out/$version.yaml|" \
      -e "s|src: package/finplan.service|src: $out/$version.service|" \
      .goreleaser.yaml > "$out/$version.build.yaml"
  printf '\nsnapshot:\n  version_template: "%s"\n' "$version" >> "$out/$version.build.yaml"
  cp package/config.yaml "$out/$version.yaml"
  cp package/finplan.service "$out/$version.service"
  if [[ $version == 0.0.2 ]]; then
    sed -i 's/max_backups: 7/max_backups: 8/' "$out/$version.yaml"
    sed -i 's/^Description=.*/Description=Finplan upgrade fixture/' "$out/$version.service"
  fi
  goreleaser release --config "$out/$version.build.yaml" --snapshot --clean --skip=publish
  (cd "$dir" && sha256sum --check checksums.txt)
done

for state in active inactive; do
  echo "Upgrade with service $state on $1"
  echo "$state" > "$out/state"
  bash package/test/boot.sh "$1" upgrade "$PWD/$out"
done
