# Forge Web wire protocol (version 1)

The server talks to each project's sandbox daemon over **one byte stream** (a `docker exec -i … forge-sandbox
attach` pipe, or a local socket in local mode). Many logical **channels** share that stream.
Code: `forge_sandbox/frames.py`, `protocol.py`, `mux.py`, `rpc.py`. Machine-readable forms of everything in
this document (and of the other protocols) are in `contracts/`, see "Contracts" at the end.

## Frames

```
+----------------+----------------+--------+------------------------+
| length (u32)   | channel (u32)  | type u8| payload (length bytes) |
+----------------+----------------+--------+------------------------+
```

Big endian; the header is 9 bytes; `length` ≤ 65 536. A larger length, an unknown type or a stream that ends
inside a frame is a protocol error and closes the connection.

| Type | Name | Payload |
| --- | --- | --- |
| 1 | DATA | raw bytes of a byte-stream channel (PTY, TCP forward, file transfer) |
| 2 | MESSAGE | the last (or only) part of one UTF-8 JSON object |
| 3 | MESSAGE_MORE | a part of a JSON object; more parts follow |
| 4 | OPEN | JSON `{"kind": str, "args": {...}}` — open the channel with this id |
| 5 | OPEN_OK | empty — the channel is open |
| 6 | OPEN_FAIL | JSON `{"code": str, "message": str}` |
| 7 | CLOSE | empty — the sender sends nothing more on this channel |
| 8 | CREDIT | u32 — the receiver may now send that many more payload bytes |

## Channels

- Channel **0** is the control channel; it exists from the start.
- The **server** opens odd ids (1, 3, 5, …), the **daemon** even ids (2, 4, …). Opening an id of the wrong
  parity, or one in use, is a protocol error. A side may refuse more than 256 open channels
  (`too_many_channels`).
- A channel is gone once both sides sent CLOSE. Frames that arrive for an unknown channel are ignored (they
  may still be in flight after a close).

## Flow control

Each side may send at most **WINDOW** (1 MiB) payload bytes per channel before the receiver grants more with
CREDIT frames. The receiver grants what its application has consumed — when that reaches half the window, or
whenever nothing is left to read. A peer that sends more than it was granted breaks the protocol and is cut
off. So a channel nobody reads (a stalled terminal, a flooding process) only blocks its own sender.

Write order: OPEN, OPEN_OK, OPEN_FAIL, CREDIT and every frame of the control channel go first; DATA, MESSAGE
and CLOSE of the other channels follow in the order they were sent (CLOSE stays behind its channel's data).

A JSON message is at most 1 MiB (the window); larger content (big files, archives) uses a byte-stream channel.

## Control channel

The first message each side sends is `hello`:

```json
{"type": "hello", "protocol": 1, "role": "daemon", "version": "0.1.0", "info": {"workspace": "/workspace"}}
```

A different `protocol` number fails the handshake (`ProtocolMismatch`); the server then recreates the
container from the current image (the project's volumes are kept).

After that the control channel carries calls in both directions:

```json
{"type": "request", "id": 7, "method": "fs.read", "params": {"path": "src/app.py"}}
{"type": "response", "id": 7, "ok": true, "result": {"text": "..."}}
{"type": "response", "id": 8, "ok": false, "error": {"code": "not_found", "message": "no such file"}}
{"type": "notify", "method": "procs.exited", "params": {"id": "p1", "code": 0}}
```

A handler failure that is not an expected error is answered with code `internal` and no details, because
the peer may be untrusted; the details go to the local log. Parameters are validated by the models in
`forge_sandbox/methods.py`; a bad one is answered with `bad_params` naming the field.

## Daemon methods (server → daemon)

| Method | Parameters | Result |
| --- | --- | --- |
| `fs.list` / `fs.stat` | `path` | entries `{name, type, size, mtime}` / one entry |
| `fs.read` | `path`, `limit` (≤ 900 000), `offset` | `{path, size, mtime, offset, truncated, binary, text \| base64}` (parts after the first are always base64) |
| `fs.write` | `path`, `text` or `base64`, `create_dirs`, `expected_mtime` | `{path, size, mtime}`; `conflict` if changed |
| `fs.unzip` | `path` (the archive), `dest`, `strip_root`, `max_bytes` | `{files, bytes, root}`; `unsafe_archive` (paths that leave, links, devices), `bad_archive`, `too_large` (entries, unpacked bytes, compression ratio) |
| `fs.usage` | — | `{bytes, files, complete}` — regular files only, links not followed |
| `fs.write_part` | `path`, `upload` (16 hex), `base64`, `last`, `create_dirs`, `abort` | `{path, received, done: false}`, then `{path, size, mtime, done: true}`; parts go to a hidden file that the last part moves into place |
| `fs.mkdir` / `fs.rename` / `fs.delete` | `path` / `src`, `dst` / `path`, `recursive` | `{path}` |
| `procs.start` | `argv` or `command`, `cwd`, `env`, `name` | program info (`id`, `pid`, `running`, …) |
| `procs.list` / `procs.output` / `procs.stop` | — / `id`, `since`, `limit` / `id` | info / `{lines, from, next, …}` / info |
| `pty.create` / `pty.list` / `pty.resize` / `pty.close` | `cols`, `rows`, `cwd`, `argv` / — / `id`, `cols`, `rows` / `id` | terminal info |
| `forward.listen` | `target`, `port` (0 = any) | `{target, port}` on 127.0.0.1 inside the sandbox |
| `ports.list` | `owned` (only ports of programs the daemon started; in local mode the host's other programs listen too) | listening ports `{port, address}` (without the daemon's own) |
| `git.init` | — | `{created}` — makes the workspace a git repository on branch `main` unless it is one, and keeps Forge's working files out of its commits (`git_failed` if `git init` fails) |
| `git.snapshot` | `previous` (the previous snapshot's ref `refs/forge-web/snapshots/<n>`, or none), `full` (pack everything, not only what is new since `previous`) | W66: records the working tree as it is (untracked files included, ignored ones and Forge's working files left out) as a commit under `refs/forge-web/snapshots/<n>`, through a temporary index, never touching the user's branch, HEAD, index or files, and packs it as `.git/forge-transfer/snapshot.bundle` for the server to keep. `{unchanged: true, ref, commit, tree}` when the tree is the previous snapshot's, else `{unchanged: false, ref, commit, tree, full, bundle, size}`; older snapshot refs are dropped. `no_repo`, `git_failed` |
| `git.snapshot_restore` | `bundles` (names `snap-<32 hex>.bundle` of the chain, oldest first, in the transfer folder), `commit`, `branch` (`restore/YYYY-MM-DD-HHMM`) | `{branch, commit}` — reads the bundles, makes a new branch at the snapshot's commit (a `-2`, `-3`, … suffix if the name is taken) and deletes the bundles; `not_found` when the commit is not in what was sent, `git_failed` |
| `git.status` / `git.diff` | — / `path`, `staged`, `limit` | `{repo, branch, upstream, ahead, behind, files}` / `{diff, truncated}` |
| `git.stage` / `git.unstage` / `git.discard` | `paths` | `{ok}` — discard resets tracked files to HEAD and deletes new ones |
| `git.commit` | `message`, `name`, `email` | `{commit}`; `nothing_staged` |
| `git.branches` / `git.switch` | — / `branch`, `create` | `{current, branches}` / `{current}` |
| `git.log` | `limit` | `{commits: [{commit, author, email, time, subject}]}` |
| `git.remote` / `git.set_remote` | — / `url` | `{url}` |
| `git.bundle_out` | `branch` | `{bundle, head}` — packs the branch into `.git/forge-transfer/push.bundle` for a git job |
| `git.archive` | `commit` | `{path, size, commit}` — packs the commit's files as committed into `.git/forge-transfer/release.tar.gz` for a release (W22b) |
| `git.bundle_clone` | `url` | `{branch}` — checks out what a clone job left (`clone.bundle`, `clone.head`) and points `origin` at `url` |
| `git.bundle_in` | `branch` | `{merged, head \| reason}` — takes `.git/forge-transfer/fetch.bundle` as `origin/<branch>` and fast-forwards a checked-out branch |
| `git.files` | `query`, `limit` | `{files, total}` — files not ignored by git, best matches first (name, then path, then letters in order) |
| `chat.open` | `chat_id`, `options`, `env` | chat info `{chat_id, state, seq, session_id, pending}` |
| `chat.send` | `chat_id`, `text` (a prompt, or a `/command`), `attachments` (W45: up to 10 `{path, name, media_type, size}` under `.forge/attachments/`) | chat info; `busy` while a turn runs |
| `chat.answer` | `chat_id`, `request_id`, `answer` | `{accepted}` — only the first answer is accepted |
| `chat.cancel` / `chat.close` / `chat.list` | `chat_id` / `chat_id` / — | chat info / chat info / all chats |
| `chat.warm` | — | `{warm: true}` — starts a spare worker (Forge already imported, no chat yet) unless one is waiting, so the next `chat.open` starts at once; the daemon also warms the next one after each chat takes the spare. A failure only means the next chat starts cold |
| `daemon.info` | — | the hello info |

Notification (daemon → server): `procs.exited {id, exit_code}`.

There are **47** methods in all (`contracts/methods.json` lists them with their parameter models, read from
the handler tables); `forward.listen` is in `forward.py`, the rest in the daemon's other modules.

### Chat options (`chat.open`)

`options` is a `ChatOptions` (`contracts/schemas/sandbox/ChatOptions.json`); every key is optional and unknown
keys are refused. How the worker turns them into Forge's configuration is in `forge_sandbox/worker.py`
(`config_overrides`):

| Option | Meaning |
| --- | --- |
| `mode` | `ask` (approve every change), `edits` (default; changes run, commands ask), `auto` |
| `model`, `roles`, `effort`, `providers` | `provider/model` for every role, per-role fallback chains, reasoning effort (`auto`, `low`, `medium`, `high`), provider configurations (name → `ProviderConfig`) |
| `agents`, `max_parallel_agents` | the admin's built-in agents (W53, written as Forge agent files), and the plan's limit on agents at once (W56) |
| `sandbox_mode`, `max_cost_usd` | Forge's sandbox mode and cost limit |
| `apple_url`, `apple_token_env`, `apple_max_mb`, `apple_review` | Apple projects: where the server's Mac build service is (the gateway inside the sandbox, `http://127.0.0.1:<port>`), the variable holding the run token, the upload limit, and `apple_review`: the worker sets Forge's `apple.review` so Apple's guidelines are checked (a Forge config key, not a method) |
| `app_review` | sets Forge's `app.review`: the release review, the blueprint and the go-live question (S66–S68) |
| `product_url`, `product_flow`, `apps_domain`, `code_private` | the agent's product tools (W54; a stdio MCP server `forge_web` is added), Forge Web's own flow (W55), the apps domain, and the owner's plan hiding the code from people (W57) |
| `fake_script` | FakeProvider turns (development and tests only) |

## Channel kinds

| Kind | Opened by | Arguments | Carries |
| --- | --- | --- | --- |
| `chat` | server | `chat_id`, `after_seq` | messages: `hello` (chat info + `oldest`), `gap` (items before `oldest` are gone), then `{"type": "item", "seq", "item"}` in order |
| `pty` | server | `id` | DATA both ways (output / keystrokes, scrollback first); a `{"type": "resize", "cols", "rows"}` message; the daemon closes it after the last output once the terminal has ended |
| `connect` | server | `port` | DATA to and from 127.0.0.1:`port` (else [::1]:`port`) inside the sandbox (live preview); the daemon's own listeners are refused |
| `forward` | daemon | `target` | DATA to and from a server target (LLM gateway, egress proxy); unknown targets are refused |

A sandbox may open nothing but `forward` channels.

## Chat items

Every item a chat produces gets the next `seq` (1, 2, 3, …) and stays in the daemon's buffer (the last
20 000), so a server that comes back asks for everything after the last `seq` it stored.

| `type` | From | Fields |
| --- | --- | --- |
| `user` | daemon | `text` — a message the user sent; `attachments` — the files that went with it (W45) |
| `ready` | worker | `session_id`, `turns`, `commands` (`name`, `usage`, `help`, `custom`) — the Forge session is open; the slash commands it understands |
| `status` | worker | `state`: `running` or `idle` |
| `event` | worker | `event` — a Forge event (`kind` = `model_delta`, `tool_started`, …) |
| `request` | worker | `id`, `kind` (`approval` \| `question`), `payload` (`call` + `reason`, or `questions`) |
| `request_resolved` | daemon | `id`, and `answer` or `cancelled: true` |
| `command_result` | worker | `command`, `text` |
| `turn` | worker | `prompt`, `ok`, `summary`, `report`, `files_changed`, `usage`, `seconds`, maybe `cancelled`/`error` |
| `error` | worker | `message` |
| `worker_exited` | daemon | `exit_code` |
| `oversized` | daemon | an item too large for one message (`original_type`, `event_kind`) |

Answers: approvals `{"allow": bool, "remember": bool, "feedback": str}`; questions
`{"answers": [{"question_index": 0, "values": ["…"]}]}` or `{"dismissed": true}`. An answer that does not
fit counts as "no" (approvals) or "dismissed" (questions).

Worker ↔ daemon (inside the sandbox) is one JSON object per line on the worker's stdin/stdout:
`start {options}`, `prompt {text}`, `answer {id, answer}`, `cancel`, `shutdown` in; the items above out.

Git actions from the web UI run with `core.hooksPath=/dev/null`: repository hooks never run for them.

Pushing and pulling never happen in the sandbox: the server runs a git job (a throwaway container, or a
child process in local mode) that only exchanges bundle files with the project, has the user's token on
stdin and runs git with no system or global config, no hooks, https only and no redirects.

## Contracts (`contracts/`)

`contracts/` is generated from the Python code by `scripts/export_contracts.py` and never edited by hand
(`uv run python scripts/export_contracts.py`; `--check` fails when the files are stale, and
`tests/test_contracts_export.py` does the same and reads every vector back with the product code). It is what a
port to another language is checked against; running the exporter twice changes nothing.

| Path | Contents |
| --- | --- |
| `schemas/<group>/<Model>.json`, `schemas/index.json` | one JSON Schema per wire model (pydantic's), groups `sandbox`, `mac`, `host`, `windows`, `devices`; the index gives each model's source `module:Class`. What a schema cannot say (custom validators) is under `x-validators` |
| `methods.json` | the 47 control-channel methods with their parameter models, the notification, the four channel kinds and their argument models |
| `vectors/frames.json` | the frame header, the type codes, example frames as hex, a split message, streams a reader must refuse, connection-level cases (credit overrun, wrong channel parity, bad CREDIT) with the outcome of the product's `Mux`, control messages as written and as parsed |
| `vectors/fernet.json`, `multifernet.json` | stored secrets (`Vault.encrypt`) with fixed IVs and times; keys that rotate |
| `vectors/purpose_keys.json`, `sign.json`, `run_token.json` | `Vault.derive(purpose)`, the WireGuard key pair derived from the master key, `sign()`, signed cookies, the chats' gateway tokens |
| `vectors/argon2id.json`, `token_hash.json`, `totp.json` | password hashes (fixed salt), verification (also `$argon2i$`/`$argon2d$`, no stored hash) and the length rules in code points; how access tokens, join codes and recovery codes are stored; the second factor |
| `vectors/sealed.json`, `fbk1.json` | secrets sealed to a host (X25519, HKDF-SHA256, ChaCha20-Poly1305) and the `FBK1` backup file format |
| `vectors/caddy.json`, `app_host.json` | the host's edge: Caddy's whole configuration for lists of live apps, and an app's host name (`scripts/export_caddy_golden.py`) |
| `vectors/firewall.json`, `wg_quick.json` | the input of `iptables-restore` for the apps' and the mesh chains, and a node's `forge0.conf` |

Every vector file has a `how` field that describes the procedure in a few sentences. All keys are fake (bytes
0x00…0x1f and the like); the random values (IVs, nonces, salts, one-time keys) and the clock are fixed by the
exporter, so a port can reproduce every output byte for byte. Where a procedure can fail, the file also has
`reject` cases (broken tokens, cookies, boxes, backup files, byte streams, a connection that breaks the rules),
and where the product does something a port must not copy (for example `compare_digest` raising `TypeError`
on a non-ASCII signature or digit string), the case carries a `product_bug` note and the product's behaviour as
it is today. The Mac, host and Windows protocols are HTTP with JSON bodies (`wire` modules, each documented at its
top); their endpoints are:

| Worker | Endpoints (all but `join` with `Authorization: Bearer <worker token>`) |
| --- | --- |
| Mac (`fmw_…`) | `POST /api/mac/poll`, `GET /api/mac/jobs/<id>/source`, `GET /api/mac/jobs/<id>/signing`, `POST /api/mac/jobs/<id>/archive`, `POST /api/mac/jobs/<id>/result` |
| Host (`fhw_…`) | `POST /api/host/join` (no token: a one-time `fjn_…` code), `POST /api/host/poll`, `GET /api/host/mesh`, `GET /api/host/jobs/<id>/source`, `GET /api/host/jobs/<id>/secrets` (sealed), `POST /api/host/jobs/<id>/archive` (a backup file), `POST /api/host/jobs/<id>/artifact` (an Android bundle), `POST /api/host/jobs/<id>/result`, `POST /api/host/metrics`, `GET /api/host/downloads` and `GET /api/host/downloads/<app>/<name>`, `GET`/`PUT /api/host/blob/<id>` |
| Windows (`fww_…`) | `POST /api/win/poll`, `GET /api/win/jobs/<id>/source`, `POST /api/win/jobs/<id>/package`, `POST /api/win/jobs/<id>/result` |
| Device sessions (host and Windows) | `device_wire`, under `/api/host/devices` and `/api/win/devices`: `POST …/poll`, `GET …/<session>/source`, `POST …/<session>/next`, `POST …/<session>/answer`, `POST …/<session>/ended` |

The device wire exists twice (`forge_hostworker.device_wire`, `forge_winworker.device_wire`); the two are the
same text, and the export lists both under `schemas/devices/`.
