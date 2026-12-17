# Linux releases

The release workflow builds two static Linux archives, two Debian packages, two RPMs and one multi-platform container image. Both Linux binaries embed the UI. The build job has read-only repository access.

## Update Go

When Go ships a new stable release, update the `go` directive in [go.mod](go.mod) to the [latest stable version](https://go.dev/dl/), including the patch number. All Go workflows read that file with `go-version-file`. GoReleaser checks each Linux binary with `go version -m` before archiving it and fails if the compiler differs from `go.mod`.

The update PR triggers a release preview. Check the race, PostgreSQL, browser and release smoke tests before merging. After merging, follow the publishing steps below with a fresh tag to rebuild both archives, the packages and the container image. Deploy the new tag or digest to pick up the updated Go runtime.

## Preview without publishing

The [Linux release workflow](.github/workflows/release.yml) runs one read-only snapshot build on Ubuntu for PRs that touch packaging, release inputs, Go dependencies or installed startup. This includes the CLI and file logging, configuration, storage and its embedded SQL migrations, the initial plan and its types, and the Go HTTP handlers. The snapshot uses the same archive, image and package checks as a release, with a 30-minute job limit. PRs need no publishing credentials. Only a `v*` tag push can upload release artifacts or publish.

| Example PR changing only this file | Snapshot and package installation |
| --- | --- |
| `cmd/finplan/file_logging.go` or `internal/config/config.go` | Runs |
| `internal/storage/permissions_unix.go` or a new SQL file in `internal/storage/migrations/` | Runs |
| `package/config.yaml` | Runs |
| `cmd/finplan/main_test.go`, `internal/finance/tax.go`, `browser/fixtures.mjs` or `README.md` | Skips |

Run **Linux release** from the Actions tab using **Run workflow**, or change a release file in a PR. Both use the snapshot path. For local testing use Go from go.mod, GoReleaser OSS v2.20.6, Docker Buildx with amd64 and arm64 execution support (QEMU on a single-architecture machine), Skopeo, jq, curl, dpkg-deb, rpm, rpm2cpio, cpio and GNU coreutils on Linux.

```sh
bash package/test/lifecycle.sh
goreleaser check
goreleaser release --snapshot --clean --skip=publish
bash scripts/release-smoke.sh
bash scripts/package-smoke.sh
```

The release smoke test checks all six hashes, assembles an OCI archive from those binaries, prints and validates its index, then loads each architecture into Docker. For each one it fetches the UI, saves a fictional plan and reads it back in a replacement container with the same volume. Test ports bind to loopback and requests use the image’s default browser origin.

The package smoke test compares all four packaged executables with the tested binaries. Disposable Debian and Fedora containers run on both amd64 and arm64 using Docker's `--platform` option and QEMU when needed. APT and DNF resolve package dependencies before installing test tools. Each run checks the installed architecture, systemd unit, file modes, non-root startup, saving a plan, reinstalling over edited configuration, rotation, reading the saved revision after restart and removal. For a live systemd check, follow the [service instructions](#linux-packages) on a disposable host. Check `systemctl status finplan` and `systemd-analyze security finplan.service` and confirm the plan survives a restart.

## Compatibility review

Follow [the breaking-change policy](AGENTS.md) during PR review. Check the exact remote tag and the PR title before accepting any break. Pushing `v1.0.0` permanently ends the pre-GA exception. Before tagging GA, verify that both database engines pass the migration and restart suites. After GA, require compatible upgrades from released schemas and keep their migrations immutable. Document backup and restore steps for schema changes in the release notes.

## Publish and verify

From a reviewed commit on main, create and push a semantic version tag such as `v1.2.3`. Use a fresh tag for each release. The tag must also be a valid container tag. Only a `v*` tag push enables the publishing job. It copies the tested image to GHCR and attaches the archives, packages and checksums to a GitHub Release. The repository token needs package write access to the GHCR package.

```sh
version=v1.2.3
gh release download "$version" --repo jsirianni/finplan -p '*.tar.gz' -p '*.deb' -p '*.rpm' -p checksums.txt
sha256sum --check checksums.txt
image=ghcr.io/jsirianni/finplan:$version
docker buildx imagetools inspect "$image"
docker pull "$image"
docker run --rm -e FINPLAN_AUTH_MODE=local -p 127.0.0.1:8080:8080 -v finplan-data:/data "$image"
```

Expect `linux/amd64` and `linux/arm64`. The Docker client selects the host architecture. Pin the complete version tag or use `ghcr.io/jsirianni/finplan@sha256:…` with the top-level digest from inspection. There is no floating latest tag. Sign in to GHCR before pulling a private package.

Open http://127.0.0.1:8080/. The process runs as UID and GID 65532. Mount a writable volume at `/data`. Restrict network access since this command explicitly enables a shared account without login. For a different host port, set the matching `FINPLAN_SERVER_PUBLIC_URL` as shown in [configuration](CONFIGURATION.md).

## Linux packages

Download and verify the release files as above. Use the `amd64` filename on x86_64 and `arm64` on aarch64. Choose the matching command for your distribution. These examples use version 1.2.3 on amd64.

```sh
sudo apt install ./finplan_1.2.3_linux_amd64.deb
sudo dnf install ./finplan_1.2.3_linux_amd64.rpm
```

The package creates a locked `finplan` account with a non-login shell. It requires a private `finplan` group because that group can read configuration secrets. An existing account and group must belong exclusively to this service. Review [the packaged defaults](package/config.yaml) in `/etc/finplan/config.yaml` before enabling the service. It serves http://127.0.0.1:8080/ on the same machine. Any local user who can reach it shares access to the plans. Configure [authentication](AUTHENTICATION.md) before exposing the service. Keep the file owned by root with group finplan and mode 0640.

```sh
sudo systemctl enable --now finplan
sudo systemctl status finplan
sudo tail /var/log/finplan/finplan.log
```

The service runs `/usr/bin/finplan --config /etc/finplan/config.yaml` from `/var/lib/finplan`. SQLite data lives in `/var/lib/finplan/data/finplan.db`. The unit permits persistent writes in its state and log directories. Put custom data and logs there or adjust the systemd sandbox with a drop-in. The [rotating log](CONFIGURATION.md#server-logging) uses 100 MiB files, seven gzip backups and 30 days of retention. Use `journalctl -u finplan` for configuration and log initialization errors.

Back up data before upgrading. Install the new package using the same command with the new filename. Keep local edits if prompted by dpkg and review any new configuration supplied by the package manager. Installation and upgrades reload systemd when available. The operator controls enablement, startup and restarts. Run `sudo systemctl restart finplan` after an upgrade or configuration change.

To uninstall, run `sudo systemctl disable --now finplan`, then `sudo apt remove finplan` or `sudo dnf remove finplan`. Final removal attempts to stop the service. The account, data and logs remain on disk. Manage configuration backups and removal separately.
