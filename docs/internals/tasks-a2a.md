<!--
Copyright (c) 2026 Max Pilzys, https://github.com/maxpill
SPDX-License-Identifier: MIT
-->

# Tasks and A2A

Tasks and the A2A server are owned by `internal/delegate` (`delegate.Run`) and `internal/a2a`. `swrm ask` and `swrm a2a serve` are thin callers of `delegate.Run`. Each CLI's headless command comes from `adapter.TaskRunner`, which builds the command and parses one output line.

`conformance.Task` checks a runner against `testdata/task.jsonl`, the recorded output of a real turn.

## Read-only tasks are enforced by the CLI

- A read-only task must be held by the CLI's own flags. The prompt cannot ask the model to stay read-only, because the model can still write. The flag set must hold when the model is told to write, including on resume.
- Claude: `--tools Read,Grep,Glob --strict-mcp-config`.
- agy: `--settings` with deny rules. `--mode plan` alone only asks for approval.
- Codex: `--sandbox read-only` alone does not hold. `approvals_reviewer = "auto_review"` approved a write outside the sandbox. An allow rule in `rules/` (`/bin/zsh -df -c`) ran outside it under `approval_policy="never"`. MCP servers also run outside it, and `-c mcp_servers={}` removes none of them.
- So a read-only Codex task passes `--ignore-user-config --ignore-rules --disable plugins --disable apps`. It carries over only `model` and `model_reasoning_effort`.
- A custom `model_provider` is an error in a read-only task, because the task cannot load it. Such a task runs only with `--write`.
- Never add a bypass flag.

## Reading is not secrecy

- A task agent can read any file the user can read.
- The A2A server says so when it starts.

## Process handling

- The prompt goes on stdin.
- The CLI runs in its own process group. On cancel or timeout, swrm sends SIGTERM to the group. After `stopGrace` (3 s), it sends SIGKILL to the group.
- A turn without its end event, or without an answer, is an error.

## Sessions and continuation

- A task keeps its session. It can be continued and it shows in the history.
- `Task.Session` continues a session from the history. It uses `account.SessionEnv`.
- `Task.SessionID` continues a session that `Run` started. It runs on the variant named in the `Result`, because a preset without a home cannot be found from the session.
- Neither form fails over to another account.
- Codex's sandbox hides the macOS keychain. Asked from inside it, Claude answers "Not logged in". Run `swrm ask` from Codex outside the sandbox, with an approval.

## Nesting and write locks

- `SWRM_ASK_DEPTH` counts nested asks. `maxDepth` is 2, so agents cannot ask each other past two levels.
- `--write` takes a flock per real folder (`config.RealPathKey`), in `state/ask/`. A second writing task in the same folder fails at once.

## A2A server

- The server listens on `127.0.0.1` only. There is no flag to change this (`Serve`).
- It refuses a `Host` header that is not loopback, and any request with an `Origin` header. A web page can reach loopback through its own origin or a rebound DNS name.
- The CLI, folder and `--write` come from the operator who starts the server. A request cannot set them.
- The agent card is public. It names neither the folder nor the account.
- `ServerToken` returns the server token and unsets `SWRM_A2A_TOKEN`, so the agents it runs never inherit `$SWRM_A2A_TOKEN`.
- The token file is `state/a2a-token` under the swrm home (`TokenPath`).
- An unknown `contextId` is refused. Contexts live in memory only. Starting a new one would answer without the history.
- `Serve` returns after its running tasks have ended.

## A2A client

- The client sends the token from the token file only to loopback addresses.
- For a non-loopback address, it sends only `$SWRM_A2A_TOKEN`.
- It sends the token only to the origin the user named.
- It follows no redirects (`CheckRedirect`).
- It refuses an agent card whose JSON-RPC address is on another server (`sameOrigin`).

## Dependency check

- `github.com/a2aproject/a2a-go/v2` v2.9.0 pulls in no gRPC or OpenTelemetry through the packages swrm uses.
- After a bump, compare startup time and `hook exec` against the previous binary.
