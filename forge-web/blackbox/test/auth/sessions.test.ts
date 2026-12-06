// Each person's signed-in browsers: listing and ending them
// (Python: tests/test_access.py test_people_see_and_end_their_own_sessions).

import { expect, test } from "vitest";
import { PASSWORD, browserOn, describeOn, invitedAccount } from "../../src/context.ts";

interface SessionView {
  id: string;
  current: boolean;
  ip: string;
  user_agent: string;
  created_at: number;
  last_seen_at: number;
}

describeOn("invite", "signed-in browsers", (server) => {
  test("people see their own sessions and end the others; nobody ends someone else's", async () => {
    const owner = await invitedAccount(server, "owner");
    const second = browserOn(server);
    const login = await second.post("/api/auth/login", { email: owner.email, password: PASSWORD }, {
      headers: { "user-agent": "second-browser/1.0" },
    });
    expect(login.status).toBe(200);
    const sessions = (await owner.browser.get("/api/auth/sessions")).json<SessionView[]>();
    expect(sessions).toHaveLength(2);
    expect(sessions.filter((s) => s.current)).toHaveLength(1);
    const other = sessions.find((s) => !s.current)!;
    expect(other.id).toHaveLength(16); // the start of the stored hash, never the token
    expect(second.cookie("forge_session")).not.toContain(other.id);
    expect(other.ip).toBe(second.ip); // the address the proxy reported
    expect(other.user_agent).toBe("second-browser/1.0");
    expect(sessions.find((s) => s.current)!.ip).toBe(owner.browser.ip);

    const outsider = await invitedAccount(server, "outsider");
    const meddle = await outsider.browser.delete(`/api/auth/sessions/${other.id}`);
    expect(meddle.status).toBe(204);
    expect((await second.get("/api/me")).status).toBe(200); // not theirs to end
    expect((await owner.browser.delete("/api/auth/sessions/abc")).status).toBe(404); // too short
    const ended = await owner.browser.delete(`/api/auth/sessions/${other.id}`);
    expect(ended.status).toBe(204);
    expect((await second.get("/api/me")).status).toBe(401);
    expect((await owner.browser.get("/api/me")).status).toBe(200);
    expect((await owner.browser.get("/api/auth/sessions")).json<SessionView[]>()).toHaveLength(1);
  });
});
