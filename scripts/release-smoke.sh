#!/usr/bin/env bash
set -euo pipefail

cd dist/release
sha256sum --check checksums.txt
mkdir -p context/rootfs/data
touch context/rootfs/data/.keep
for arch in amd64 arm64; do
  mkdir -p "context/linux_$arch"
  tar -xzf finplan_*_linux_"$arch".tar.gz -C "context/linux_$arch" finplan
done

docker buildx build --platform linux/amd64,linux/arm64 --provenance=false \
  --output type=oci,dest=image.tar -f ../../Dockerfile context
skopeo inspect --raw oci-archive:image.tar | tee index.json | jq -e '
  [.manifests[].platform | .os + "/" + .architecture] | sort == ["linux/amd64","linux/arm64"]'

smoke() (
  arch=$1
  image="finplan-smoke:$$-$arch"
  skopeo --override-os linux --override-arch "$arch" copy oci-archive:image.tar "docker-daemon:$image"
  volume=$(docker volume create)
  container=
  cleanup() {
    if [[ -n $container ]]; then docker rm -f "$container" >/dev/null; fi
    docker volume rm "$volume" >/dev/null
    docker image rm "$image" >/dev/null
  }
  trap cleanup EXIT
  # A wildcard listener without an authentication choice must fail closed.
  if timeout 20 docker run --rm --platform "linux/$arch" "$image" >startup.log 2>&1; then
    echo "Image accepted an implicit shared account" >&2
    exit 1
  fi
  grep -q 'FINPLAN_AUTH_MODE' startup.log
  for pass in save reload; do
    container=$(docker run -d -e FINPLAN_AUTH_MODE=local --platform "linux/$arch" -p 127.0.0.1::8080 -v "$volume:/data" "$image")
    url="http://$(docker port "$container" 8080/tcp)"
    headers=(-H 'Host: 127.0.0.1:8080' -H 'Origin: http://127.0.0.1:8080')
    # The proxy may reset or close connections until the container is ready.
    # Retry only the idempotent probe, bounding both each attempt and the retry window.
    curl -fsS --max-time 3 --retry 20 --retry-delay 1 --retry-max-time 30 --retry-all-errors \
      "${headers[@]}" "$url/" -o page.html
    grep -q 'app.js' page.html
    if [[ $pass == save ]]; then
      curl -fsS "${headers[@]}" --json '{"Name":"Smoke"}' "$url/api/v1/plans" | jq -e '.Name == "Smoke"'
    else
      curl -fsS "${headers[@]}" "$url/api/v1/plans" | jq -e 'any(.[]; .Name == "Smoke")'
    fi
    # Check the actual mounted file without a shell in the distroless image.
    docker cp "$container:/data/finplan.db" - | tar -tvf - | awk '
      $1 == "-rw-------" { private = 1 }
      END { exit !private }'
    docker rm -f "$container" >/dev/null
    container=
  done
)

smoke amd64
smoke arm64
