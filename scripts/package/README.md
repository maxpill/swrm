![swrm: one terminal app for all your coding agents](https://raw.githubusercontent.com/maxpill/swrm/main/docs/assets/social-preview.png)

swrm sits around the command-line agents you already use: Claude Code, Codex, OpenCode, Antigravity and Cursor. It gives them one session browser, one shared config, and a way to hand work from one to another.

## Install

macOS and Linux, on arm64 and x64:

```sh
uv tool install swrm-cli    # or: pipx install swrm-cli
```

Then run `swrm` for the session browser, or `swrm wizard` to share config between your CLIs.

To look around first, run `uvx swrm-cli`. Nothing is installed, so swrm does not write its command guard into your CLIs from there.

Before you uninstall swrm, [take its guard out of your CLIs](https://github.com/maxpill/swrm/blob/main/docs/configuration.md#updating-and-removing). The guard denies every command once the program is gone.

[Documentation and source](https://github.com/maxpill/swrm) · [Changelog](https://github.com/maxpill/swrm/blob/main/CHANGELOG.md) · [Issues](https://github.com/maxpill/swrm/issues)
