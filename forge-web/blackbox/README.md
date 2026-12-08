# Forge Web black-box suite

Tests that start a Forge Web server **by command** and speak to it only over HTTP and WebSocket
(card UW01 in `docs/UMBAU.md` on `main`). They know nothing of the implementation: no Python
import, no database access. In phase 4 the same suite must pass against the Python server and the
TypeScript server; each server card extends it area by area. This first part covers **auth**.

```bash
cd forge-web && uv sync            # the server under test (default command)
cd blackbox && npm ci
npm run gate                       # tsc --noEmit, then vitest run
```

`npm run gate` is `tsc --noEmit && vitest run` (the Forge Web stack has no Biome).

## How it runs

`src/global-setup.ts` starts, in parallel and once per run:

- a **mail stand-in** (`src/mail.ts`): a minimal SMTP server that keeps every message, and an HTTP
  endpoint the test files read them from (verification and reset links come from there);
  its parser is checked by `test/mail.test.ts` (Python's single part and nodemailer's multipart);
- a **GitHub stand-in** (`src/github.ts`): authorize, token exchange (with PKCE and client
  secret checked, each code once), `/api/v3/user` and `/user/emails`, plus an endpoint where a test
  registers the GitHub account it signs in as;
- one **server per profile** (`src/profiles.ts`), each with a fresh data folder:

| Profile | Settings | Used for |
| --- | --- | --- |
| `fresh` | defaults | the first admin with the setup token |
| `invite` | defaults (invite-only, no mail), GitHub | sign-in, cookies, CSRF, origins, invites, sessions, password change, sign-in limits |
| `open` | open sign-up for `example.com`, mail, Google, GitHub, a second GitHub, Apple, Facebook | sign-up with mail, resets, two-factor, providers, sign-up/mail/code limits |
| `approval` | sign-up with approval | approvals, the last admin |
| `https` | `public_url` https, open sign-up without mail, `admin_two_factor` | `__Host-` cookies, admins' two-factor |
| `nopasswords` | `auth.passwords = false` | password sign-in turned off |

The suite makes the first admin of every server but `fresh` and hands its session to the tests.
Test files run in parallel against these servers; every test makes its own accounts (unique
addresses) and every browser has its own client address, so tests do not disturb each other.

### Environment variables

| Variable | Meaning |
| --- | --- |
| `FORGE_WEB_BLACKBOX_CMD` | the command that starts a server (default `uv run forge-web serve`), run in a shell |
| `FORGE_WEB_BLACKBOX_CWD` | its working folder (default: `forge-web/`) |
| `FORGE_WEB_BLACKBOX_URL` | use a server that runs already: only the tests that hold for any server with default settings run; the others are skipped |
| `FORGE_WEB_BLACKBOX_START_TIMEOUT_MS` | how long a server may take to answer (default 90 000) |
| `FORGE_WEB_BLACKBOX_KEEP` | keep the servers' data folders (with `server.log`) after the run |

## What a server must offer the suite

The Python server offers all of it today; the TypeScript server must keep it.

1. It reads `FORGE_WEB_DATA_DIR` (an empty folder) and `FORGE_WEB_CONFIG` (a `forge-web.toml` in
   it, with the settings of the profile and `server.host`/`server.port`), and ignores the rest of
   the suite's environment (`FORGE_WEB_*` variables are removed before the start).
2. `GET /api/health` answers 200 once it serves.
3. While it has no account it prints `…/setup#token=<token>` on stdout or stderr, and
   `POST /api/auth/setup` with that token and a weak password answers 422 (the token is checked
   before the password). The suite uses this to make sure the server answering on the port is the
   one it started; another one (403/409), or a server that ends early, means the port was taken
   and the start is tried again on a new port (up to 3 times).
4. It ends on SIGTERM to its process group (Windows: `taskkill /T /F` on the process tree).
5. It trusts `X-Forwarded-For` and `X-Forwarded-Proto` from loopback, as behind its reverse proxy:
   the suite plays that proxy, and rate limits and the session list are per client address.
6. It sends mail over plain SMTP to `auth.smtp.host`/`port` (`starttls = false`, no login), as
   one text part or multipart (text/plain and/or text/html; 7bit, quoted-printable or base64; RFC
   2047 subjects); links are read from the text part, else from the HTML part.
7. A GitHub provider's `url` (GitHub Enterprise) may be `http://127.0.0.1:<port>`.

## Python tests and their black-box counterparts

Ported means: the same requests, status codes, error texts (`detail`), cookie attributes and
limits, observed from outside. Where Python reads the database, the suite observes the effect over
the API (for example the admin's audit log instead of `AuditEntry` rows); where Python writes the
database (`person()`, `onetime.issue`), the suite makes the same state through the API (sign-up,
confirmation mail, invites, admin reset links, provider sign-in).

| Python test | Black-box test | Not ported, and why |
| --- | --- | --- |
| `test_auth.py::test_password_rules` | `setup.test.ts` weak passwords; `signup.test.ts` weak passwords | — |
| `test_auth.py::test_first_admin_with_the_setup_token` | `setup.test.ts` (4 tests) | — |
| `test_auth.py::test_sign_in_sign_out_and_rate_limit` | `sign-in.test.ts` sign in, see yourself, sign out; `rate-limits.test.ts` ten tries per address | — |
| `test_auth.py::test_changing_requests_need_the_csrf_value` | `csrf-origin.test.ts` CSRF tests | — |
| `test_auth.py::test_cross_site_requests_are_refused` | `csrf-origin.test.ts` cross-site, own origin, WebSocket | — |
| `test_auth.py::test_invite_only_sign_up` | `signup.test.ts` invite-only sign-up | — |
| `test_auth.py::test_approval_mode_waits_for_an_admin` | `signup.test.ts` sign-up with approval | — |
| `test_auth.py::test_open_mode_with_allowed_domains` | `signup.test.ts` other domains; open sign-up without mail | — |
| `test_auth.py::test_password_reset_link_signs_out_everywhere` | `passwords.test.ts` the mailed link …; a newer reset mail leaves the older links working, using one ends the others | — |
| `test_auth.py::test_weak_passwords_and_bad_emails_are_refused` | `setup.test.ts` weak passwords and bad emails | "no user rows": observed as `setup_needed` still true |
| `test_auth.py::test_an_email_link_confirms_but_does_not_sign_in` | `signup.test.ts` a new account waits for its address | `email_verified` column: observed as a working login |
| `test_auth.py::test_password_accounts_turned_off_means_no_password_sign_in` | `no-passwords.test.ts` | — |
| `test_auth.py::test_a_new_password_ends_old_reset_links` | `passwords.test.ts` changing the password ends the open reset links | — |
| `test_auth.py::test_unconfirmed_accounts_are_not_added_to_projects_while_mail_works` | — | projects and members area (later card); switches SMTP on and off at run time |
| `test_totp.py::test_rfc_6238_vectors` | `test/totp.test.ts` (the suite's own helper, also against `contracts/vectors/totp.json`) | — |
| `test_totp.py::test_codes_are_accepted_once_and_near_now` | `totp.test.ts` replayed, three steps old, next step accepted; secret format and `otpauth://` link | the server's clock cannot be set: a code one step ahead is accepted and three steps old refused; one step behind would need waiting for the next step |
| `test_totp.py::test_recovery_codes` | `totp.test.ts` setting it up … (10 unique codes, format, case and dashes ignored) | — |
| `test_sec_secret_checks.py::test_codes_over_http` | `totp.test.ts` codes and cookies that are not ASCII …; `setup.test.ts` a wrong setup token … | codes from before SEC-W7 need a database write |
| `test_sec_secret_checks.py::test_cookies_headers_and_state_over_http` | `csrf-origin.test.ts` changing requests need …; `oauth.test.ts` a state or flow cookie that is not ASCII … | preview cookie, mail and payments relay tokens: their areas (later cards) |
| `test_sec_secret_checks.py::test_run_tokens_with_non_ascii_text_are_401` | — | the gateway listens on the server's private socket only (later card) |
| `test_totp.py::test_setting_up_and_signing_in_with_two_factor` | `totp.test.ts` setting it up … | "secret encrypted at rest" needs the database |
| `test_totp.py::test_turning_it_on_signs_out_other_browsers` | `totp.test.ts` | — |
| `test_totp.py::test_a_second_factor_cannot_be_skipped` | `totp.test.ts` it cannot be skipped … | — |
| `test_totp.py::test_admins_must_use_two_factor_when_the_server_says_so` | `https.test.ts` admins must turn two-factor on … | database row check: observed as a login without code |
| `test_sessions_cookie.py::test_over_https_only_the_host_cookie_counts` | `https.test.ts` (2 tests); `sign-in.test.ts` cookie attributes over HTTP | — |
| `test_oauth.py::test_pkce_and_claims_rules` | PKCE checked by the GitHub stand-in in every sign-in | ID-token claims (issuer, audience, expiry, nonce) need Google's or an OIDC token endpoint: Google's is fixed, an OIDC issuer must be `https://` |
| `test_oauth.py::test_providers_without_a_secret_are_off` | `oauth.test.ts` the sign-in page lists … (`nosecret` missing) | — |
| `test_oauth.py::test_the_sign_in_page_lists_the_providers` | `oauth.test.ts` the sign-in page lists … | the OIDC provider (needs an `https://` issuer) |
| `test_oauth.py::test_google_creates_an_account_and_finds_it_again` | `oauth.test.ts` Google: the browser goes to Google …; GitHub creates an account … | Google's token endpoint is fixed: the whole sign-in runs with GitHub |
| `test_oauth.py::test_a_verified_email_links_the_existing_account` | `oauth.test.ts` a verified email links … | — |
| `test_oauth.py::test_an_account_with_a_password_is_not_joined_by_email` | `oauth.test.ts` | — |
| `test_oauth.py::test_unverified_emails_are_never_linked` | `oauth.test.ts` unverified emails … (both GitHub providers) | Google's and OIDC's `email_verified` |
| `test_oauth.py::test_an_account_squatting_an_email_is_not_joined` | `oauth.test.ts` | — |
| `test_oauth.py::test_state_nonce_and_audience_must_match` | `oauth.test.ts` Google: an answer with another state … | nonce, audience, expiry, issuer of the ID token (see above) |
| `test_oauth.py::test_a_code_works_once` | `oauth.test.ts` a code works once (GitHub) | — |
| `test_oauth.py::test_after_sign_in_only_paths_of_this_site` | `oauth.test.ts` afterwards only paths of this site | — |
| `test_oauth.py::test_invite_mode_needs_an_invite` | `oauth.test.ts` a provider sign-up needs an invite too | — |
| `test_oauth.py::test_disabled_accounts_cannot_sign_in` | `oauth.test.ts`; `sign-in.test.ts` disabled accounts | — |
| `test_oauth.py::test_a_provider_sign_in_still_asks_for_the_second_factor` | `oauth.test.ts` | — |
| `test_oauth.py::test_linking_and_unlinking` | `oauth.test.ts` linking and unlinking … | — |
| `test_oauth.py::test_the_repository_grant_is_stored_encrypted` | `oauth.test.ts` a repository grant … | "encrypted in the database": observed as the token never coming back |
| `test_oauth.py::test_personal_tokens` | `oauth.test.ts` personal access tokens … | — |
| `test_oauth.py::test_openid_connect_with_a_trusted_issuer` | — | the issuer must be `https://`; the suite has no TLS stand-in |
| `test_oauth_social.py::test_apple_and_facebook_need_their_settings` | `oauth.test.ts` the sign-in page lists … (`apple-2` with a bad key missing) | `apple_name()` is a unit of the Python code |
| `test_oauth_social.py::test_sign_in_with_apple` | `oauth.test.ts` Apple: asks for name and email … | Apple's token endpoint is fixed |
| `test_oauth_social.py::test_apple_answers_only_from_apple_and_only_once` | `oauth.test.ts` Apple: its answer is taken only … | — |
| `test_oauth_social.py::test_facebook_needs_trusted_emails` | `oauth.test.ts` Facebook: asks for email and profile | Facebook's Graph API is fixed |
| `test_server.py::test_sign_in_is_required` | `sign-in.test.ts` without a session; `csrf-origin.test.ts` WebSocket without a session | the development login needs dev mode with local isolation (later card); here only its refusal |
| `test_access.py::test_admins_manage_accounts` | `signup.test.ts` approval, the last admin; `sign-in.test.ts` disabled accounts; `passwords.test.ts` admin's reset link | the user list itself is the admin area (later card) |
| `test_access.py::test_admins_invite_and_withdraw` | `signup.test.ts` an invite gives its role; a withdrawn invite is gone | — |
| `test_access.py::test_people_see_and_end_their_own_sessions` | `sessions.test.ts` | — |
| `test_access.py::test_strangers_must_sign_in_everywhere` | `sign-in.test.ts` (`/api/me`, `/api/projects`, `/api/auth/sessions`) | every route: the route table is the access area (later card) |
| `test_admin.py::test_profile_default_model_and_password` | `passwords.test.ts` the current password is needed … | profile and default model of chats: settings and chats areas (later cards) |

Beyond the Python tests, the suite also checks (security cases from the review of this card):
`Origin: null` refused over HTTP and on the WebSocket; no session fixation (a session value the
browser brought, even a real one of another account, is never adopted at sign-in); a wrong
password for disabled, waiting and unconfirmed accounts answered exactly as for an unknown
address (`enumeration.test.ts`); a redeemed reset link ending the other open links while newer
mails leave older links valid. And: the logout's cookie removal (Max-Age or Expires, at the
cookie's own path), a replayed session
token after logout, another user's CSRF value, the pending two-factor cookie's attributes, a
password reset that still asks for the second factor, the per-address sign-in limit (30), the
sign-up (10), reset-mail (3) and code (10) limits, the flow cookie's attributes, a tampered flow
cookie, a cancelled provider sign-in, and the client address in the session list.
