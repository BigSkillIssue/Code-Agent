// The servers the suite runs, each with the settings one group of tests needs. Settings go into the
// server's `forge-web.toml`; every server gets a fresh data folder.

import { generateKeyPairSync } from "node:crypto";
import type { TomlTable } from "./server.ts";

export const PROFILES = ["fresh", "invite", "open", "approval", "https", "nopasswords"] as const;
export type Profile = (typeof PROFILES)[number];

export const PASSWORD = "correct horse battery";
export const HTTPS_URL = "https://forge.blackbox.test";

export interface StandIns {
  smtpPort: number;
  githubUrl: string;
}

// Docker isolation is only named, never used: no test opens a project. Local isolation would
// refuse sign-ups (everyone could run commands on the server), so the auth tests need docker.
const BASE: TomlTable = { sandbox: { isolation: "docker" } };

/** A Sign in with Apple key (P-256, PKCS#8 PEM), made for this run. */
function appleKey(): string {
  const { privateKey } = generateKeyPairSync("ec", { namedCurve: "prime256v1" });
  return privateKey.export({ type: "pkcs8", format: "pem" }).toString();
}

function github(url: string): TomlTable {
  return { client_id: "github-app", client_secret: "gh-secret", url };
}

/** The settings of each profile. */
export function profileSettings(stand: StandIns): Record<Profile, TomlTable> {
  return {
    // Defaults only: invite-only sign-up, no mail; nobody has set it up yet.
    fresh: { ...BASE },
    // Defaults plus GitHub (the stand-in), with a first admin.
    invite: { ...BASE, auth: { providers: { github: github(stand.githubUrl) } } },
    // Open sign-up for one domain, mail to the stand-in, every kind of sign-in provider.
    open: {
      ...BASE,
      auth: {
        signup: "open",
        allowed_domains: ["example.com"],
        smtp: { host: "127.0.0.1", port: stand.smtpPort, from_address: "forge@blackbox.test", starttls: false },
        providers: {
          google: { client_id: "google-app", client_secret: "g-secret" },
          github: github(stand.githubUrl),
          ghe2: {
            kind: "github",
            label: "GitHub Enterprise",
            client_id: "ghe2-app",
            client_secret: "ghe2-secret",
            url: stand.githubUrl,
          },
          apple: {
            client_id: "com.example.forge.web",
            client_secret: appleKey(),
            team_id: "TEAM123456",
            key_id: "KEY1234567",
          },
          facebook: { client_id: "fb-app", client_secret: "fb-secret" },
          nosecret: { kind: "github", client_id: "no-secret-app" }, // off: no client secret
          // off: an Apple provider's secret must be a P-256 key
          "apple-2": { kind: "apple", client_id: "x", client_secret: "not a key", team_id: "T", key_id: "K" },
        },
      },
    },
    // Sign-up waits for an admin's approval; no mail.
    approval: { ...BASE, auth: { signup: "approval" } },
    // Reached over HTTPS through a proxy (public_url), open sign-up without mail, and admins
    // must use two-factor sign-in.
    https: { ...BASE, server: { public_url: HTTPS_URL }, auth: { signup: "open", admin_two_factor: true } },
    // Password accounts turned off (sign-in through providers only); the first admin still sets
    // a password at setup.
    nopasswords: { ...BASE, auth: { passwords: false } },
  };
}

/** Whether the suite makes the first admin of this profile's server. */
export function hasAdmin(profile: Profile): boolean {
  return profile !== "fresh";
}
