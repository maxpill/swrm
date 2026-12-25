# Releasing

A pushed `v*` tag starts `.github/workflows/release.yml`. It runs vet and the tests with the race detector, then GoReleaser builds macOS and Linux archives for amd64 and arm64, writes `SHA256SUMS`, publishes the GitHub release and updates the Homebrew cask. Two more jobs put the same binaries on npm and PyPI, and a last one, `try`, installs the release from every channel on macOS and Linux.

| Channel         | Name                                             | Made by                              |
| --------------- | ------------------------------------------------ | ------------------------------------ |
| GitHub release  | `swrm_<version>_<os>_<arch>.tar.gz`              | GoReleaser                           |
| Homebrew        | cask `maxpill/tap/swrm`                          | GoReleaser                           |
| npm             | `swrm` and four `@maxpill/swrm-<os>-<cpu>`       | `scripts/package`, job `npm`         |
| PyPI            | `swrm-cli`; `swrm` there is another project      | `scripts/package`, job `pypi`        |

## Cutting a release

1. Set the version and date in `CHANGELOG.md`.
2. Run `go vet ./...`, `go test ./...` and `goreleaser check`. CI must be green on macOS and Linux for the commit you tag.
3. Try the packaging without publishing: `goreleaser release --snapshot --clean`. `dist/` should hold four archives and `SHA256SUMS`, and each archive should hold `swrm`, `LICENSE`, `README.md`, `CHANGELOG.md` and `licenses/`.
4. Tag and push: `git tag v0.3.0 && git push origin v0.3.0`.
5. The `try` job must be green. From the previous release, run `swrm self-update`.

If `npm` or `pypi` fails, run that job again. Both read the archives of the published release and skip a version that is already there. A version number on npm or PyPI can never be used twice.

A tag such as `v0.3.0-rc1` becomes a prerelease. `install.sh` and `swrm self-update` follow `releases/latest`, so they never offer it. npm gets it under the tag `next`, PyPI as `0.3.0rc1`, and Homebrew not at all.

## Rules

- **The archive name is shared.** `.goreleaser.yaml`, `install.sh` and `internal/install/selfupdate.go` all build `swrm_<version>_<os>_<arch>.tar.gz`. Change it in all three or not at all.
- **Verify before replacing.** Self-update checks the SHA-256, runs the downloaded binary's `--version` and compares the release number, and only then renames it over the old one. swrm is the guard hook of every CLI, so a binary that does not start turns each tool call into a deny.
- **Replace by rename.** `install.sh` stages the new file next to the target and renames it. A running swrm keeps its old file.
- **Install recipes of other CLIs** have one source, `Descriptor().Install`. They run through `install.ShellCmd`, which is `bash -o pipefail -c`. Without `pipefail`, a failed `curl … | bash` exits 0.
- **Licences.** `scripts/third-party-licenses.sh` runs before every build and collects the licence of each linked module, the Go standard library and `internal/chromalexers` into `licenses/`. The directory is generated and not committed.

## npm and PyPI

`go run ./scripts/package <archives> <output>` checks the archives against `SHA256SUMS` and builds the npm folders and the wheels from them. Every channel therefore ships the same bytes.

- **No install script.** npm 12 does not run `postinstall`, so the binary comes from the platform package that npm picks through `optionalDependencies`. `bin/swrm` is a short shell script that finds it and replaces itself with it. No Node process stays behind.
- **Every caller must see a stable path.** The guard hook holds the full path of swrm, and an update moves a binary inside `node_modules`. `config.SwrmBinary` therefore pins the command on `PATH`, and pins nothing from the caches of `npx`, `pnpm dlx`, `uvx` and `pipx run`. A sync from there says so instead of writing the hook.
- **`swrm self-update` leaves these installs alone** and prints the command of the package manager.
- **No stored tokens.** Both registries trust `release.yml` in this repository (trusted publishing, OIDC). Renaming the file breaks both.
- **A new npm package needs one publish by hand** before it can trust a workflow. Publish an empty `0.0.0`, then run `npm trust github <package> --repo maxpill/swrm --file release.yml --allow-publish`. The trust lapses when nothing is published within two days. On PyPI the publisher is set in the project's settings, under Publishing.
- **PyPI rejects unusual ZIP files**, among them entries with a data descriptor, which Go's `zip.CreateHeader` always writes. `twine check` does not notice. The wheels are therefore written with `CreateRaw`, and a test guards it.
- To try the packages before a tag, publish them to a local registry such as Verdaccio and install them in a container with a temporary `HOME`.

## Homebrew

GoReleaser writes `Casks/swrm.rb` in `maxpill/homebrew-tap`.

- The default Actions token cannot write to another repository. The secret `HOMEBREW_TAP_DEPLOY_KEY` is the private half of an SSH deploy key that can write to the tap only.
- Without that secret the cask step is skipped, and the release still succeeds.
- The binaries are not signed. The cask removes the quarantine attribute after installation; otherwise Gatekeeper refuses to run them.
- The README names an install command only once that channel has been published and installed.

## Repository settings

Check these before the first public release:

- Actions are enabled, and the CI jobs are required on `main`.
- Force pushes to `main` and deletion of `main` are blocked.
- Secret scanning with push protection is on.
- Private vulnerability reporting is on. `SECURITY.md` and the issue form link to it.
- `docs/assets/social-preview.png` is uploaded under Settings → General → Social preview. GitHub has no API for it.
- Dependabot alerts are on. `.github/dependabot.yml` covers version updates.
