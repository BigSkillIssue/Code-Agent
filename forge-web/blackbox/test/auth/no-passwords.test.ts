// A server with password accounts turned off: sign-in goes through providers only
// (Python: tests/test_auth.py test_password_accounts_turned_off_means_no_password_sign_in).

import { expect, test } from "vitest";
import { PASSWORD, adminOn, browserOn, describeOn, uniqueEmail } from "../../src/context.ts";

describeOn("nopasswords", "password accounts turned off", (server) => {
  test("the sign-in page says so, and passwords neither sign in, sign up nor reset", async () => {
    const browser = browserOn(server);
    expect((await browser.get("/api/auth/config")).json().passwords).toBe(false);
    const login = await browser.post("/api/auth/login", { email: server.admin!.email, password: PASSWORD });
    expect(login.status).toBe(403);
    expect(login.detail).toBe("password sign-in is turned off on this server");
    const signup = await browser.post("/api/auth/signup", { email: uniqueEmail("new"), password: PASSWORD });
    expect(signup.status).toBe(403);
    expect(signup.detail).toBe("password accounts are turned off");
    const made = await adminOn(server).post(`/api/admin/users/${server.admin!.id}/reset-link`);
    const token = String(made.json().link).split("#token=")[1];
    const reset = await browser.post("/api/auth/reset", { token, password: "a brand new password" });
    expect(reset.status).toBe(403);
    expect(reset.detail).toBe("password sign-in is turned off on this server");
    const change = await adminOn(server).post("/api/me/password", { current: PASSWORD, new: "a brand new password" });
    expect(change.status).toBe(403);
    expect(change.detail).toBe("password accounts are turned off");
  });
});
