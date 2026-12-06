// Before any test: start the stand-ins (mail, GitHub) and every profile's server in parallel, make
// the first admins, and hand the addresses to the test files. Afterwards: stop everything.
//
// FORGE_WEB_BLACKBOX_URL: use a server that runs already instead; only the tests that hold for any
// server with default settings run then (the others need a server configured for them).

import type { TestProject } from "vitest/node";
import { Browser } from "./client.ts";
import type { AdminInfo, Blackbox, ServerInfo } from "./context.ts";
import { startGithub } from "./github.ts";
import { startMailSink } from "./mail.ts";
import { HTTPS_URL, PASSWORD, PROFILES, hasAdmin, profileSettings, type Profile } from "./profiles.ts";
import { startServer, type RunningServer } from "./server.ts";

/** Make the first admin with the setup token and keep their session for the tests. */
async function makeAdmin(info: ServerInfo): Promise<AdminInfo> {
  const browser = new Browser(info.url, { https: info.https });
  const email = `admin-${info.name}@example.com`;
  const answer = await browser.post("/api/auth/setup", {
    token: info.setupToken,
    email,
    name: "Admin",
    password: PASSWORD,
  });
  if (answer.status !== 200) throw new Error(`${info.name}: setup failed: ${answer.status} ${answer.text}`);
  const cookies: Record<string, string> = {};
  for (const cookie of answer.cookies) cookies[cookie.name] = cookie.value;
  return { id: answer.json<{ id: string }>().id, email, password: PASSWORD, cookies };
}

export default async function setup(project: TestProject): Promise<() => Promise<void>> {
  const external = process.env.FORGE_WEB_BLACKBOX_URL;
  const mail = await startMailSink();
  const github = await startGithub();
  const running: RunningServer[] = [];
  const servers: Partial<Record<Profile | "any", ServerInfo>> = {};
  const teardown = async () => {
    await Promise.all(running.map((server) => server.stop()));
    await Promise.all([mail.close(), github.close()]);
  };
  try {
    if (external) {
      servers.any = { name: "any", url: external.replace(/\/$/, ""), https: false, setupToken: "" };
    } else {
      const settings = profileSettings({ smtpPort: mail.smtpPort, githubUrl: github.url });
      const started = await Promise.allSettled(
        PROFILES.map(async (profile) => {
          const server = await startServer(profile, settings[profile]);
          running.push(server);
          const https = profile === "https";
          const info: ServerInfo = { name: profile, url: server.url, https, setupToken: server.setupToken };
          if (https) info.publicUrl = HTTPS_URL;
          if (hasAdmin(profile)) info.admin = await makeAdmin(info);
          servers[profile] = info;
        }),
      );
      const failed = started.find((result) => result.status === "rejected");
      if (failed) throw (failed as PromiseRejectedResult).reason;
      if (servers.invite !== undefined) servers.any = servers.invite;
    }
  } catch (error) {
    await teardown();
    throw error;
  }
  const context: Blackbox = { external: Boolean(external), servers, mailUrl: mail.controlUrl, githubUrl: github.url };
  project.provide("blackbox", context);
  return teardown;
}
