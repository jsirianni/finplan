# Linux releases

The release workflow builds two static Linux archives and one multi-platform container image. The UI is embedded in both binaries. There are no OS packages. The build job has read-only repository access.

## Update Go

When Go ships a new stable release, update the `go` directive in [go.mod](go.mod) to the [latest stable version](https://go.dev/dl/), including the patch number. All Go workflows read that file with `go-version-file`. GoReleaser checks each Linux binary with `go version -m` before archiving it and fails if the compiler differs from `go.mod`.

The update PR triggers a release preview. Check the race, PostgreSQL, browser and release smoke tests before merging. After merging, follow the publishing steps below with a fresh tag to rebuild both archives and the container image. Deploy the new tag or digest to pick up the updated Go runtime.

## Preview without publishing

Run **Linux release** from the Actions tab using **Run workflow**, or change a release file in a PR. Both use the snapshot path. For local testing use Go from go.mod, GoReleaser OSS v2.20.6, Docker Buildx with amd64 and arm64 execution support (QEMU on a single-architecture machine), Skopeo, jq, curl and GNU coreutils on Linux.

```sh
goreleaser check
goreleaser release --snapshot --clean --skip=publish
bash scripts/release-smoke.sh
```

The script checks the archive hashes, assembles an OCI archive from those binaries, prints and validates its index, then loads each architecture into Docker. For each one it fetches the UI, saves a fictional plan and reads it back in a replacement container with the same volume. Test ports bind to loopback and requests use the image’s default browser origin.

## Publish and verify

From a reviewed commit on main, create and push a semantic version tag such as `v1.2.3`. Use a fresh tag for each release. The tag must also be a valid container tag. Only a `v*` tag push enables the publishing job. It copies the tested image to GHCR and attaches the archives and checksums to a GitHub Release. The repository token needs package write access to the GHCR package.

```sh
version=v1.2.3
gh release download "$version" --repo jsirianni/finplan -p '*.tar.gz' -p checksums.txt
sha256sum --check checksums.txt
image=ghcr.io/jsirianni/finplan:$version
docker buildx imagetools inspect "$image"
docker pull "$image"
docker run --rm -e FINPLAN_AUTH_MODE=local -p 127.0.0.1:8080:8080 -v finplan-data:/data "$image"
```

Expect `linux/amd64` and `linux/arm64`. The Docker client selects the host architecture. Pin the complete version tag or use `ghcr.io/jsirianni/finplan@sha256:…` with the top-level digest from inspection. There is no floating latest tag. Sign in to GHCR before pulling a private package.

Open http://127.0.0.1:8080/. The process runs as UID and GID 65532. Mount a writable volume at `/data`. Restrict network access since this command explicitly enables a shared account without login. For a different host port, set the matching `FINPLAN_SERVER_PUBLIC_URL` as shown in [configuration](CONFIGURATION.md).
