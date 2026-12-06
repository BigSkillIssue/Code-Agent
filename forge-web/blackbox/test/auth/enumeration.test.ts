// A wrong password tells nothing about the account: for disabled, waiting and unconfirmed
// accounts the answer is the one an unknown address gets (the password is checked before the
// account's state; Python: forge_web/auth/routes.py login).

import { expect, test } from "vitest";
import type { Answer } from "../../src/client.ts";
import {
  PASSWORD,
  adminOn,
  browserOn,
  describeOn,
  invitedAccount,
  uniqueEmail,
  type ServerInfo,
} from "../../src/context.ts";

/** The parts of an answer an attacker sees. */
function seen(answer: Answer): unknown {
  return { status: answer.status, detail: answer.detail, cookies: answer.cookies.map((c) => c.name) };
}

async function wrongPassword(server: ServerInfo, email: string): Promise<unknown> {
  return seen(await browserOn(server).post("/api/auth/login", { email, password: "wrong password!" }));
}

async function unknown(server: ServerInfo): Promise<unknown> {
  return seen(await browserOn(server).post("/api/auth/login", { email: uniqueEmail("nobody"), password: "wrong password!" }));
}

const NOTHING = { status: 401, detail: "wrong email or password", cookies: [] };

describeOn("invite", "a wrong password for a disabled account", (server) => {
  test("is answered as for an unknown address", async () => {
    const account = await invitedAccount(server, "disabled");
    expect((await adminOn(server).patch(`/api/admin/users/${account.id}`, { status: "disabled" })).status).toBe(200);
    expect(await unknown(server)).toEqual(NOTHING);
    expect(await wrongPassword(server, account.email)).toEqual(NOTHING);
    const right = await browserOn(server).post("/api/auth/login", { email: account.email, password: PASSWORD });
    expect(right.status).toBe(403); // only the right password learns the state
  });
});

describeOn("approval", "a wrong password for an account waiting for approval", (server) => {
  test("is answered as for an unknown address", async () => {
    const email = uniqueEmail("waiting");
    expect((await browserOn(server).post("/api/auth/signup", { email, password: PASSWORD })).json().status).toBe("pending");
    expect(await unknown(server)).toEqual(NOTHING);
    expect(await wrongPassword(server, email)).toEqual(NOTHING);
  });
});

describeOn("open", "a wrong password for an unconfirmed account", (server) => {
  test("is answered as for an unknown address", async () => {
    const email = uniqueEmail("unconfirmed");
    expect((await browserOn(server).post("/api/auth/signup", { email, password: PASSWORD })).json().status).toBe("unverified");
    expect(await unknown(server)).toEqual(NOTHING);
    expect(await wrongPassword(server, email)).toEqual(NOTHING);
  });
});
