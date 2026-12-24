# Releasing

A pushed `v*` tag starts `.github/workflows/release.yml`. It runs vet and the tests with the race detector, then GoReleaser builds macOS and Linux archives for amd64 and arm64, writes `SHA256SUMS`, publishes the GitHub release and updates the Homebrew cask.

## Cutting a release

1. Set the version and date in `CHANGELOG.md`.
2. Run `go vet ./...`, `go test ./...` and `goreleaser check`. CI must be green on macOS and Linux for the commit you tag.
3. Try the packaging without publishing: `goreleaser release --snapshot --clean`. `dist/` should hold four archives and `SHA256SUMS`, and each archive should hold `swrm`, `LICENSE`, `README.md`, `CHANGELOG.md` and `licenses/`.
4. Tag and push: `git tag v0.3.0 && git push origin v0.3.0`.
5. Install the result with `install.sh` on a clean machine or container, then run `swrm --version`. From the previous release, run `swrm self-update`.

A tag such as `v0.3.0-rc1` becomes a prerelease. `install.sh` and `swrm self-update` follow `releases/latest`, so they never offer it.

## Rules

- **The archive name is shared.** `.goreleaser.yaml`, `install.sh` and `internal/install/selfupdate.go` all build `swrm_<version>_<os>_<arch>.tar.gz`. Change it in all three or not at all.
- **Verify before replacing.** Self-update checks the SHA-256, runs the downloaded binary's `--version` and compares the release number, and only then renames it over the old one. swrm is the guard hook of every CLI, so a binary that does not start turns each tool call into a deny.
- **Replace by rename.** `install.sh` stages the new file next to the target and renames it. A running swrm keeps its old file.
- **Install recipes of other CLIs** have one source, `Descriptor().Install`. They run through `install.ShellCmd`, which is `bash -o pipefail -c`. Without `pipefail`, a failed `curl … | bash` exits 0.
- **Licences.** `scripts/third-party-licenses.sh` runs before every build and collects the licence of each linked module, the Go standard library and `internal/chromalexers` into `licenses/`. The directory is generated and not committed.

## Homebrew

GoReleaser writes `Casks/swrm.rb` in `maxpill/homebrew-tap`.

- The default Actions token cannot write to another repository. `HOMEBREW_TAP_GITHUB_TOKEN` must be a fine-grained token with write access to the contents of the tap only.
- Without that secret the cask step is skipped, and the release still succeeds.
- The binaries are not signed. The cask removes the quarantine attribute after installation; otherwise Gatekeeper refuses to run them.
- The README names a Homebrew command only once a cask has been published and installed.

## Repository settings

Check these before the first public release:

- Actions are enabled, and the CI jobs are required on `main`.
- Force pushes to `main` and deletion of `main` are blocked.
- Secret scanning with push protection is on.
- Private vulnerability reporting is on. `SECURITY.md` and the issue form link to it.
- `docs/assets/social-preview.png` is uploaded under Settings → General → Social preview. GitHub has no API for it.
- Dependabot alerts are on. `.github/dependabot.yml` covers version updates.
