# Forge Web security

Who may do what, where the boundaries are, what was checked, and the risks that are accepted on purpose.
Read this before changing sign-in, the gateway, containers, previews or the files API.

## Threat model

Forge Web is built for **people you do not trust**: anyone who can sign up may be hostile. They have a
terminal and an AI agent inside their project, so they control everything in their container,
including the sandbox daemon itself. They must not be able to:

- reach the host, other containers, the server's internal services, the local network or cloud metadata;
- read or change projects, chats, files or terminals of people who did not add them;
- get the server's LLM keys, other people's keys, git tokens or the vault's master key;
- spend more than their limits on the server's keys;
- touch files on the host (outside a server folder an admin opened for them on purpose);
- attack other people's browsers through a live preview, or the main app through a file or chat;
- take the server down with oversized or endless data from their container or browser.

The server operator and admins are trusted. The machine's Docker daemon is trusted.

## Boundaries

```
Browser ──(main origin: sessions, CSRF, origin checks)──▶ Server ──(docker exec pipe)──▶ Container
Browser ──(preview domain: own cookie, never the session)──▶ Preview proxy ──(connect channel)──▶ port
Container ──(forward channel)──▶ Gateway (run token)   Container ──(forward channel)──▶ Egress proxy
```

**The container is the only boundary between users.** Everything that comes out of it is hostile:

- Frames are length-checked (64 KiB) and credit-limited per channel; the control channel goes first, so
  a flooding terminal never stalls approvals or other chats (`docs/PROTOCOL.md`).
- Messages are validated (pydantic, `forge.events.parse_event`) and capped; tool output is cut before it
  is stored; a worker's own usage numbers are never believed (the gateway meters the upstream answers).
- Paths, names and numbers from a container are never used on the host. The server never opens project
  files on the host: files live in Docker volumes and every file operation runs in the daemon, which
  refuses paths that leave `/workspace` (also through symlinks).
- What the server keeps for a container is limited in bytes, not only in count: live chat state
  (16 streaming replies and 16 tool outputs, 100 000 characters each, ids of at most 64 characters),
  open requests (50), frames that need no credit (a peer that stops reading is cut off), requests
  handled at once (the rest waits unread in the peer's window), rows waiting for the database, and
  stored history (one item at most 512 KiB, a project at most `quotas.chat_log_mb`). Browsers that
  fall behind by 32 MiB are disconnected and catch up from their last item; replays wait for the
  browser instead of piling up.

### Macs (Apple builds)

A Mac worker runs projects' code (build scripts, tests, the app itself) and is a boundary of its own:

- Each project builds in a macOS VM of its own (Tart), cloned from a prepared image and deleted after
  10 minutes without a job; projects never share a VM, and nothing secret is in the image. With
  `softnet` (the default) a VM reaches the internet but not the Mac's own network. Direct mode builds
  on the Mac itself and is meant only for CI (GitHub's Macs cannot run VMs) and for projects the
  Mac's owner trusts; `docs/EINRICHTUNG.md` (section 9) says so too.
- The image gets Forge's own wheels by file name: PyPI has an unrelated package called "forge" with
  higher version numbers, which a name-based install would pick.
- The worker connects out; it signs in with a token admins create (shown once, stored as a SHA-256
  hash) and sees only the jobs it took, while they run. Mac routes refuse browser sessions.
- The server never unpacks a project or an archive: the sandbox sends a tar.gz (size-limited), the
  Mac's VM unpacks it with tar's `data` filter (no paths or links that leave the project), and what
  comes back is checked: results are validated and size-limited, screenshots must be PNGs of at most
  12 MB, archives are size-limited and kept under their job id; a path the Mac reports is never used.
- Who may build is the server's decision (`apple.enabled`, `apple.allowed`, a grant per user, Mac
  minutes per month), checked for every job with the chat's run token, which works only while its
  chat runs.
- A user's App Store Connect team key is encrypted with the vault (like model keys) and never shown
  again; only the server signs with it (short-lived ES256 JWTs). It never goes to a sandbox, a Mac
  or a VM: signing certificates and profiles are made on the server, and only what one export needs
  goes to a fresh VM (W22b).
- Releases (W22b): a signing certificate's private key is made on the server (RSA 2048) and kept
  encrypted with the vault per user and team. An export job's offer carries no key material: the Mac
  that holds the job fetches the .p12 files (with a password made for this export only) and the
  profiles once, the server keeps them only in memory while the job runs, and the Mac signs in a VM
  made for this one job from the clean image (never the project's VM, where its code ran), with a
  keychain of its own that is deleted afterwards. The server uploads the build itself; Apple's
  upload URLs get no token, and only `https://*.apple.com` addresses are used (the local stand-in in
  tests). A release starts only on the user's click, from the project's newest approval, while the
  project is still at that commit with nothing uncommitted; it builds exactly that commit
  (`git archive`, tracked files only) and is in the audit log (`apple.release_started`,
  `apple.release_retried`).
- Store texts (W22c): Forge's draft is read from the project and shown as text only (React escapes it);
  what goes to Apple is the listing the user saved on the server, checked with Forge's own model, never
  the project's file. Saving needs the editor role and is in the audit log (`apple.listing_saved`).
- App Store (W22d): store screenshots are made on a Mac from the released commit and checked on the
  server (exact size, no transparency) before they are uploaded. Nothing reaches App Review without
  the user: "Prepare" only fills the version in preparation; "Submit" needs a confirmation that names
  the version and is refused when the release no longer belongs to the project's newest approval;
  "Release" works only for a version Apple approved. All three are in the audit log
  (`apple.submission_prepared`, `apple.submitted`, `apple.released`). The contact for App Review is
  what the user typed for this submission; Forge Web sends no other personal data to Apple.
- Accepted risk: the project's sandbox packs the commit (`git.archive`) and could hand over other
  files than the commit's; whatever it hands over is built in the project's VM like every other
  build, so the user's own sandbox can only change its own app.
- Guideline reviews, screenshots and Forge's approval question come from the project's sandbox and are
  shown as they came (review links only to apple.com pages). An approval is only the user's own
  answer "Ready for Apple" to that question, recorded by the server once Forge took it (a second answer
  to the same question is refused), with who gave it, when, the project's commit and whether anything
  was uncommitted, and written to the audit log. Opening the approval page approves nothing. The App
  Store step (W22) works from that commit and asks the user again before anything goes to Apple.
  The one exception is the agent's store publishing (W58, below), which an admin turns on.

### Containers

One container per project, made by `containers/docker.py`:

- `--network none`: no network at all. The only ways out are channels over the `docker exec` pipe: the
  gateway (models), the egress proxy (package registries) and nothing else.
- `--cap-drop ALL` plus the few capabilities the daemon needs to start programs as the `forge` user
  (uid 1000), `no-new-privileges`, read-only root file system, `tmpfs` for `/tmp`, `--pids-limit`,
  `--memory`, `--cpus`, `nofile` limit, `--pull never` (a missing image is an error, never a download).
- gVisor (`runsc`) is used when it is installed (`forge-web doctor` says whether it is).
- Disk use per project (`quotas.project_disk_mb`) is measured by Docker itself, outside the sandbox,
  every `quotas.disk_check_minutes`; a project over its quota has its container stopped. Uploads and
  messages are refused when the larger of that number and the sandbox's own is over the quota.
  Between two measurements a project can write more, so Docker's data belongs on a partition of its
  own (or on XFS with project quotas), where a full disk never stops the server.
- Idle containers stop after `sandbox.idle_minutes`. Volumes stay until the project is deleted.
- Git jobs that need a token (clone, push, pull) run in a throwaway container on the project's volume as
  uid 1000 with `core.hooksPath=/dev/null`, `core.fsmonitor=` and `protocol.file.allow=never`; the token
  comes in through a credential helper on stdin and is never written to `.git/config`. The agent itself
  cannot push; people push with the button in the Changes panel. Git jobs use Docker's default network
  (only the fixed script runs, against the one checked host): on cloud servers, block that network from
  the metadata address and the host's own services (`EINRICHTUNG.md`, section 9).
- A server folder opened as a project (admins only, under `sandbox.folder_roots`) may not have a
  comma or quote in its path, so it cannot add options to Docker's `--mount`.
- Forge's own configuration inside the container is written by the server. Projects stay "untrusted" for
  Forge, so hooks and MCP servers from a cloned repository never run.

**The Docker socket is root on the host.** Whoever can talk to it owns the machine, and the server needs
it. Run Forge Web on a machine (or VM) of its own, as its own service user; rootless Docker or a socket
proxy that only allows the calls in `containers/docker.py` lowers the damage of a server bug further.
`compose.yaml` mounts the socket into the server container for this reason only.

### Keys and tokens

- The server's LLM keys, people's own keys and GitHub tokens are encrypted at rest with the vault
  (`vault.py`, Fernet; the master key is a file in the data folder, readable by the service user
  only and never in the database, so a stolen database backup reveals no secret). None of them ever
  enters a container.
- The master key file must hold exactly 64 hex characters (32 bytes), as the server writes it;
  anything else (`00ff` used to pass as a key) stops `forge-web serve` with a clear message
  (SEC-W7). A stored secret that does not decrypt to text is refused like one made with another key.
- Secrets that people send — the signatures of cookies, run tokens, CSRF values, the setup token,
  the OAuth state, relay tokens, webhook signatures — are compared in constant time as bytes
  (`vault.same_secret`, `vault.signed`), so text that is not ASCII in a cookie, header, query or
  body is a plain "no", never a server error (SEC-W7).
- A chat gets a **run token** bound to the user and the chat, sent to the worker in its start message
  (not its environment). It works only while a run that a person started here (a message or an
  answer) goes on, and at most `gateway.run_minutes` after the last one: the sandbox's own word that a
  chat runs is not enough. The gateway accepts it only for the model paths it knows (messages, chat
  completions, responses, generateContent), only for allowed models, swaps in the real key header,
  reserves the cost before the call and settles it from the upstream's final usage report. A stream
  that breaks off before that report is charged the larger of what was reported so far and what the
  text that came through (tool-call arguments and thinking included) amounts to. Monthly limits apply
  per user and server-wide.
- The reservation is a true upper bound (SEC-W2, `gateway/policy.py`): every call asks for one
  completion (`n`, `best_of`, `candidateCount` other than 1 are refused), and every OpenAI-style body
  carries the output cap under the name its API reads. On the server's keys a call may use only
  function tools, Anthropic's client-side tools and its web search (`max_uses` at most 10, reserved
  and charged at $10 per 1,000 from `usage.server_tool_use`); other server-side tools (code
  execution, web fetch, OpenAI's built-in tools, Google Search grounding, MCP servers) are refused,
  and so are fields that route to another model or host (`models`, `route`, `provider`, `plugins`,
  ...) or bring in input stored at the provider (`previous_response_id`, `conversation`,
  `cachedContent`). A person's own key may use all of them: they pay for it.
- Local model servers (Ollama, LM Studio, vLLM) need no key and their presets point at `localhost`,
  which from the gateway is the server itself: they are offered only when an admin names their
  address in `gateway.upstreams`.
- The egress proxy only connects to the hosts in `egress.allow` (package registries and code hosts by
  default; `CONNECT` for HTTPS, absolute URLs for plain HTTP). It resolves the name itself and connects
  to that address only if it is public, so DNS tricks cannot point an allowed name at loopback, private,
  link-local or metadata addresses. Behind an `HTTPS_PROXY` of its own, the server hands that proxy only
  names it cannot resolve itself, never one that resolves to a private address.

### The agent on Forge's servers (W54)

- Forge's agent reaches its product's hosting only through the gateway's `/product/*` routes with its
  chat's run token (valid only while that chat works). Every route acts on the project of the token's
  chat; none takes an app, project or host from the sandbox, so an agent cannot address another
  product. Each call is in the audit log (`agent.deploy`, `agent.logs`, `agent.sql`, `agent.fetch`, …).
- Staging is always open to the agent; production (deploys, logs, pages, the database) only with the
  admin's `hosting.agent_production`, and production deploys keep every other gate (the same commit
  live in staging, the operator's Impressum, a paid plan, the admin's approval where it applies).
- SQL runs on the app's own database, never as the app's own role `app` (the database's superuser,
  which could leave any read-only setting and run programs in the database container with
  `COPY … TO PROGRAM`). The host worker sets up two roles without superuser rights or password
  before every query: reads run as `forge_reader` (`pg_read_all_data`) in read-only transactions,
  writes, only when the agent asks, as `forge_writer` (rows only, `pg_write_all_data`; schema
  changes are the app's migrations). A read must be one statement that starts with SELECT, WITH,
  TABLE, VALUES, EXPLAIN or SHOW, and nothing that starts with a backslash is run (psql would run
  it as its own command, `\!` being a shell). A statement timeout and a capped answer apply (SEC-W6).
  Pages are fetched server-side from the app's own host name only (the path cannot change the
  host). Production data reaches the model provider when the agent reads it: that is the reason
  for the admin's switch.
- Open: the app itself still connects as `app`, the superuser, so the app's code (which the agent
  writes and deploys to staging) can run programs in its own database container (gVisor, the app's
  network only). Making `app` an ordinary owner needs a migration of every live database (the
  official image's bootstrap superuser cannot lose its rights) and is not done yet.

### The agent and the stores (W58)

- On the user's request the agent may publish its product to the stores, but only on servers whose
  admin turned on `stores.agent_publishing`, for people whose plan includes store publishing, and
  for a commit with a passing store review. All three are checked by the server on every call to
  `/product/store/publish`; the commit, store and track are the only things the sandbox names.
- The review is recorded with the same run token that publishes, so it is a process control, not a
  security boundary: with the admin's switch on, the sandbox can record a "pass" itself. What the
  switch then lets it do in the person's name (whose run it is, from the token, never from the
  sandbox): approve the project's clean HEAD for Apple (`request_id` `store-review:…`) and upload it
  to TestFlight, and record a go-live approval of the commit (`request_id` `store-review`) to send
  its Android build to a Google Play track. A publish that does not start leaves no approval behind.
- What it cannot do: submit to App Review or release on the App Store (still the person's click on
  the release page), deploy to production hosting beyond W54's rules, or skip the admin: a Play
  release of a person who is not trusted waits for an admin also when the admin's Forge account
  (`stores.forge_account`) publishes for them, because the person's trust counts, never the
  account's (SEC-W5).

### The agent on devices (W60–W62)

- A device session runs the project's own committed app (packed by its sandbox, like a build) on a
  worker: Android on the app's own host, Windows on a Windows build machine (never a signing
  machine). The gateway's `/product/device/*` routes act on the token's project only; a worker
  reaches only the sessions it took (others get 409) and fetches the commit only while it starts.
- One session per project; it ends when the agent stops it, after `devices.idle_minutes` without an
  action, after `devices.session_minutes`, or when its worker gives up; a server restart ends all.
  Its minutes count against `devices.minutes_per_month` or the plan's `device_minutes`.
- Screenshots and the screen's elements reach the model provider, as the browser's do. What the app
  shows comes from staging (its own data), never production.
- The device offer carries only checked names (the app's slug, a Java package name) to the worker,
  which passes them to `adb` and PowerShell as arguments, never through a shell.

### Code access by plan (W57)

- A plan may leave out the code (`Limits.code_access`; people without a plan follow
  `agents.code_access_without_plan`; admins always see it). Without it the server refuses the file
  routes (reading, editing, search, downloads), git (status, diffs, log, commits, remotes, push and
  pull), terminals and their sockets; uploading files and attaching them to messages stay allowed.
- The preview (SEC-W3): without code access an editor starts only the commands the server itself
  suggests for the project (in its folder; no static file server, which would hand out every file
  and `.git`), never reads a program's output (`/preview/programs/<id>/output` needs the code),
  and sees the command lines of other programs only when they are such suggestions.
- The chat is redacted per watcher before it leaves the server (WebSocket and the events API): tool
  calls keep only the arguments that name their target (path, pattern, URL …), tool results and
  command output are not sent, streamed model text is not sent (the finished message follows),
  and fenced or indented code in the agents' answers, reports and approvals becomes "[code hidden]".
  A turn reports only how many lines were added and removed.
- The agents are told to describe the product without its code (`CODE_PRIVATE`); the server does
  not rely on that. Known gaps: a running dev server or the hosted web client serves its JavaScript
  to anyone who opens it, as any website does, and a dev server (Vite, say) may serve other files
  of the folder it runs in; a hosted app's server code stays on the server. The suggested commands run what the
  project defines (`package.json` scripts, `manage.py`), and the agent writes the project for the
  person, so someone without the code who talks the agent into exposing it is stopped only by the
  agent's instructions. The built Android and Windows packages can be downloaded; they are the
  product, compiled.

### Browser

- Sessions are random tokens stored hashed in the database, in an `HttpOnly`, `Secure`, `SameSite=Lax`
  `__Host-` cookie on HTTPS. Every changing request needs the CSRF header that matches the session;
  WebSockets check the `Origin` header.
- Changing `/api` requests from other sites are refused, with one exception: Sign in with Apple posts
  its answer from `https://appleid.apple.com` to `/api/auth/oauth/<name>/callback`. That handler
  changes nothing; it redirects to the same callback as a GET, which accepts only the attempt named
  in this browser's signed flow cookie (state and nonce), as for every other provider. Apple and
  Facebook take no PKCE; their code is bound by the client secret (Apple's a fresh ES256 JWT).
- Open sockets are checked again every 30 seconds (`live_access.py`): a terminal closes when its user
  loses the editor role, and `/api/ws` closes when the session ends or stops delivering chats the user
  may no longer read.
- Chat Markdown is rendered without raw HTML; file contents and tool output are text, never markup.
- **Previews run on a separate domain** (`p<port>-<project>.<preview domain>`, never a subdomain of the
  app). Opening one hands out a one-time ticket (60 seconds) that becomes a `__Host-forge_preview` cookie
  (`Secure`, `HttpOnly`, `SameSite=None`, `Partitioned`) for that host only; the session cookie never
  reaches a preview. The proxy strips Forge's cookies from requests, rewrites `Host` and `Origin` to
  `localhost:<port>`, refuses requests from other sites (other previews included) unless they are
  top-level `GET` navigations, and checks membership again every 30 seconds.
- Caddy asks `/api/preview/allowed-host` before it gets a certificate. The answer is yes only for a
  preview of an existing project that a member opened in the last ten minutes, and for at most 20
  ports per project a day, so nobody can make the server use up the certificate authority's limits.

### Accounts

- Passwords are hashed with argon2id (a few at a time, so a login flood cannot use up the memory);
  wrong email and wrong password take the same time and give the same answer.
- Sign-up modes: invite (default), approval by an admin, or open (optionally for some email domains).
  Open sign-up without working mail leaves new accounts waiting for an admin, because nobody can prove
  their address. Local isolation refuses strangers altogether.
- An email link confirms the address but never signs in: the account may have been made by someone else.
- Google and GitHub sign-ins join an existing account by email only when that account has a confirmed
  address and no password; otherwise its owner links the provider in their settings.
- A new password ends the person's other sessions and every reset link still open.
- Nobody becomes a member, an owner, the owner of record or the payer of a project without agreeing
  (SEC-W1): adding someone to a project (`POST /api/projects/{id}/members`) or making a member an
  owner only invites them; they accept (`POST /api/invitations/{id}`) or decline
  (`DELETE /api/invitations/{id}`) their own invitations (`GET /api/invitations`), and owners
  withdraw them. The owner of record, whose plan, keys, quota and store accounts a project uses,
  only ever passes to an owner who accepted; until one has, the last owner cannot step down or leave.
- `auth.passwords = false` turns off password sign-in, resets and "forgot password" entirely.
- Two-factor sign-in (TOTP, RFC 6238) with ten one-time recovery codes; codes are claimed with a
  compare-and-set, so a code works once. Recovery codes have 20 characters of a 31-letter alphabet
  (about 99 bits, `k7mq-x2pd-9fhw-c3ta-rv8e`) and are stored as SHA-256 (SEC-W7: they had 8
  characters, about 40 bits, which a stolen database gives up to brute force in minutes, as the
  hash has no salt; codes made before still work, so nobody is locked out — new ones come with
  turning two-factor off and on). Apart from spaces and dashes, a code with a character outside
  its alphabet is refused (`ké7mq-x2pd` used to count as `k7mqx2pd`), and authenticator codes are
  six ASCII digits. Turning it on ends the person's other sessions; an admin who
  turns it off for someone ends all of their sessions. `auth.admin_two_factor` makes it compulsory for
  admins.
- Rate limits (per IP, per email, per user): sign-in, sign-up, reset mails, provider sign-ins,
  two-factor codes, and adding project members by email (each try tells whether an address has an
  account).
- Sign-ins (also failed ones), changes of rights, members, keys, git tokens and server settings are in
  the audit log.

### The report form (W28b, SEC-W4)

- `/legal/<app>/melden` needs no sign-in, so its mails carry nothing the sender wrote: the
  confirmation names the notice number, the app and the category (DSA Art. 16(4)), and the admins'
  mail lists new notices the same way; place and reasons are read in the admin panel. Every notice
  is recorded, and the page confirms it with its number.
- Limits: 20 notices an hour per address and app, 60 an hour per address across apps (refused with
  429), 5 confirmations an hour per recipient (beyond that the notice is kept, but not mailed), and
  at most one admin mail per quarter of an hour, summing up what came in meanwhile. The counters
  live in memory (a restart resets them, as for sign-in); a pending admin mail is lost on a
  restart, the panel still shows the notices.

## What was checked

Each step had its own security tests; `tests/test_access.py` calls every API route as a signed-out
browser, an outsider, a viewer and a non-admin, and fails when a new route has no rule. W17 added
two reviews of the whole code:

1. **Sign-in and accounts** (sessions, CSRF, OAuth, resets, invites, two-factor, admin rights).
   Fixed: accounts made with someone else's address could be taken over by the address's owner signing
   in with Google or GitHub, and the other way round; the email link started a session; open sign-up
   without mail let unconfirmed addresses in; `auth.passwords = false` still allowed password sign-in
   and resets; reset links outlived a password change; turning on two-factor left other sessions open;
   two-factor codes were limited per user only; open terminals and chat sockets outlived a removal from
   the project; "forgot password" answered faster for unknown addresses; adding members by email could
   be used to probe addresses without limit and added accounts whose address was never confirmed.
2. **Sandbox and proxies** (container arguments, protocol, files, git, ZIP, terminals, preview proxy,
   gateway, egress). Found sound: the container arguments, frame and credit limits, the files API
   (downloads are attachments with `CSP: sandbox` and `nosniff`), git URL and branch checks, the
   terminal and chat sockets, the preview proxy's host parsing, cookie and header rules, the gateway's
   path and header allow lists, and the egress address checks. Fixed (W17c):
   - a stream broken off after Anthropic's first event was charged one output token, and the estimate
     for broken-off streams ignored tool-call arguments and thinking;
   - the gateway believed the sandbox when it said a chat still ran, so a run token could outlive
     its run;
   - live chat state, frames that need no credit, requests handled at once, replays to slow browsers,
     rows waiting for the database and stored chat history had no limit in bytes;
   - the disk quota relied on the sandbox's own numbers;
   - with an upstream `HTTPS_PROXY`, the egress proxy handed over names that resolve to private
     addresses;
   - local model server presets reached the server's own `localhost`;
   - a server folder path with a comma could add options to Docker's `--mount`;
   - `/api/preview/allowed-host` said yes for any port of an existing project.

## Accepted risks

- **No master key rotation yet**: the vault opens secrets made with earlier keys (MultiFernet), but
  the server builds it from `secret.key` alone and has no command to rotate; after a leaked key,
  every stored secret must be entered again. An operations gap, not a way in (noted with SEC-W7).

- **Report-form limits behind an edge**: notices forwarded by a host's edge arrive from the host's
  address, so a flood through one host can make the form answer 429 for an hour for all apps on it.

- **Two admins demoting each other at the same moment** can leave the server without an active admin.
  `forge-web user add --admin` on the server's command line can always make a new one.
- **Guessing two-factor codes slowly**: 10 tries per 15 minutes per account and 30 per IP make a guess
  succeed only after months, and every failed try is in the audit log.
- **Safari and partitioned cookies**: some Safari versions block cookies in frames of another site even
  when they are partitioned; there the preview panel shows "This preview is private", and "open in a
  new tab" works.
- **Let's Encrypt limits**: every preview host needs its own certificate unless you use a wildcard
  certificate (DNS challenge). Many projects with many ports can hit the weekly limit; large servers
  should use a wildcard certificate for the preview domain.
- **What people do with their own container** (mining, attacking allowed hosts, pushing their code
  anywhere the egress list allows) is limited by CPU, memory, time and the egress list, not prevented.
- **A project's configuration is ignored by Forge** (untrusted): repository hooks and MCP servers do not
  run. People who want them configure them in their own Forge settings.
- **A chat in someone else's project runs in their sandbox.** Its owners can read it and, while it
  runs (at most `gateway.run_minutes` after the last message or answer), use the model access it
  pays for. Add people only to projects of people they trust, and stop a chat to end its run.
- **Disk use between two measurements**: a project can write more than its quota for up to
  `quotas.disk_check_minutes` before its container stops (see Containers).
- **A node trusts the Forge Web it installs from**: `node.sh` runs as root there. The Go worker's
  checksum comes from the same server, so it finds broken downloads, not a server somebody took over.
  `node.sh --sha256` takes the value from the GitHub release instead; it fits servers that run the
  released image. The programs are neither signed nor attested yet.
- **Git jobs on Docker's default network**: a hole in git itself would reach what that network
  reaches; block the metadata address and host services there (see Containers).

## Reporting

Please report security problems privately to the server's operator, or for Forge Web itself as a
GitHub security advisory on the repository, not as a public issue.
