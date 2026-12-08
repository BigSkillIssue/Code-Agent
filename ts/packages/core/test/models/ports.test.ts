// Port of tests/test_ports.py, model part (test_port_models_have_contract_defaults); the MemoryBus and
// MemoryStore tests belong to @forge/local. Plus Python's defaults of the other port models, reading old
// session files, and a compile check of the port interfaces (Protocols of ports.py, types only).
import { describe, expect, expectTypeOf, it } from "vitest";
import {
  Answer,
  type AppleBuilder,
  AppleBuildResult,
  AppleIssue,
  AppleScreen,
  Approval,
  type BoardStore,
  type Browser,
  type BrowserFactory,
  Command,
  CommandResult,
  Conversation,
  type Event,
  type EventBus,
  type Executor,
  ModelDelta,
  NOTES_CHARS,
  PageView,
  type Renderer,
  SandboxPolicy,
  Session,
  SessionNotFoundError,
  type Store,
  Turn,
  textMessage,
} from "../../src/models/index.js";
import { keyPaths, toJson } from "./json-shape.js";

/** Asserts that a parsed model is what Python's model_dump_json() wrote, in the same key order. */
function expectPython(model: unknown, python: string): void {
  expect(toJson(model)).toEqual(JSON.parse(python));
  expect(keyPaths(model)).toEqual(keyPaths(JSON.parse(python)));
}

const SESSION_INPUT = { id: "x", project_root: "/p", created_at: 0.0, status: "waiting" };

describe("port models have the contract's defaults", () => {
  it("Command, CommandResult, SandboxPolicy and Session", () => {
    // test_port_models_have_contract_defaults
    const cmd = Command.parse({ cwd: "/tmp" });
    expect([cmd.argv, cmd.script, cmd.shell, cmd.timeout_s, cmd.env]).toEqual([null, null, "none", 120, {}]);
    const result = CommandResult.parse({ exit_code: 0, stdout: "", stderr: "" });
    expect([result.timed_out, result.sandbox_denied, result.job_id]).toEqual([false, false, null]);
    const policy = SandboxPolicy.parse({});
    expect([policy.mode, policy.writable_roots, policy.network]).toEqual(["workspace-write", [], false]);
    const session = Session.parse(SESSION_INPUT);
    expect([session.spec, session.plan, session.messages, session.summary]).toEqual([null, null, [], ""]);
  });

  it("writes them as Python does, in Python's key order", () => {
    expectPython(
      Command.parse({ cwd: "/tmp" }),
      '{"argv":null,"script":null,"shell":"none","cwd":"/tmp","timeout_s":120.0,"env":{}}',
    );
    expectPython(
      CommandResult.parse({ exit_code: 0, stdout: "", stderr: "" }),
      '{"exit_code":0,"stdout":"","stderr":"","timed_out":false,"sandbox_denied":false,"job_id":null,' +
        '"cwd":null,"pid":null,"elapsed_s":null,"total_lines":null}',
    );
    expectPython(SandboxPolicy.parse({}), '{"mode":"workspace-write","writable_roots":[],"network":false}');
    expectPython(
      Session.parse(SESSION_INPUT),
      '{"id":"x","project_root":"/p","created_at":0.0,"status":"waiting","spec":null,"plan":null,' +
        '"messages":[],"summary":"","conversation":{"notes":"","turns":[]}}',
    );
  });

  it("the other port models", () => {
    expectPython(
      Turn.parse({ prompt: "p", result: "r" }),
      '{"prompt":"p","result":"r","files":[],"ok":true,"ts":0.0}',
    );
    expectPython(Conversation.parse({}), '{"notes":"","turns":[]}');
    expectPython(
      Answer.parse({ question_index: 0, values: ["DEBUG"] }),
      '{"question_index":0,"values":["DEBUG"]}',
    );
    expectPython(Approval.parse({ allow: true }), '{"allow":true,"remember":false,"feedback":""}');
    expectPython(
      PageView.parse({ url: "https://example.com/", title: "Example" }),
      '{"url":"https://example.com/","title":"Example","image":null}',
    );
    expectPython(
      AppleIssue.parse({ severity: "error", message: "no such module" }),
      '{"severity":"error","message":"no such module","file":"","line":0}',
    );
    expectPython(
      AppleBuildResult.parse({ ok: true, platform: "ios", action: "build", scheme: "App" }),
      '{"ok":true,"platform":"ios","action":"build","scheme":"App","issues":[],"tests_run":0,"tests_failed":0,' +
        '"log_tail":"","artifact":""}',
    );
    expectPython(
      AppleScreen.parse({
        platform: "macos",
        device: "Mac",
        dark: true,
        image: { type: "image", media_type: "image/png", data_b64: "aGk=" },
      }),
      '{"platform":"macos","device":"Mac","dark":true,"image":{"type":"image","media_type":"image/png","data_b64":"aGk="}}',
    );
    expect(NOTES_CHARS).toBe(8000);
  });

  it("check what pydantic checks", () => {
    expect(CommandResult.safeParse({ stdout: "", stderr: "" }).success).toBe(false);
    expect(CommandResult.safeParse({ exit_code: null, stdout: "", stderr: "" }).success).toBe(true);
    expect(Command.safeParse({}).success).toBe(false);
    expect(Command.safeParse({ cwd: "/", shell: "zsh" }).success).toBe(false);
    expect(SandboxPolicy.safeParse({ mode: "danger" }).success).toBe(false);
    expect(Session.safeParse({ ...SESSION_INPUT, status: "paused" }).success).toBe(false);
    expect(
      AppleBuildResult.safeParse({ ok: true, platform: "tvos", action: "build", scheme: "App" }).success,
    ).toBe(false);
    expect(AppleIssue.safeParse({ severity: "note", message: "m" }).success).toBe(false);
  });
});

describe("sessions", () => {
  it("reads a session file Python wrote, dropping unknown keys and filling in new fields", () => {
    const old =
      '{"id":"x","project_root":"/p","created_at":1.5,"status":"active","legacy":1,' +
      '"messages":[{"role":"user","parts":[{"type":"text","text":"hi"}],"old":true}]}';
    expectPython(
      Session.parse(JSON.parse(old)),
      '{"id":"x","project_root":"/p","created_at":1.5,"status":"active","spec":null,"plan":null,' +
        '"messages":[{"role":"user","parts":[{"type":"text","text":"hi"}],"tool_calls":[],"tool_result":null,' +
        '"reasoning":null}],"summary":"","conversation":{"notes":"","turns":[]}}',
    );
  });

  it("gives every parse its own default lists (as pydantic copies its defaults)", () => {
    // The model half of test_store_round_trip_is_a_copy: changing one session never changes another.
    const first = Session.parse(SESSION_INPUT);
    const second = Session.parse(SESSION_INPUT);
    first.messages.push(textMessage("user", "fix the login bug"));
    first.conversation.turns.push(Turn.parse({ prompt: "p", result: "r" }));
    first.conversation.notes = "changed";
    expect(second.messages).toEqual([]);
    expect(second.conversation).toEqual({ notes: "", turns: [] });
    expect(Session.parse(SESSION_INPUT).conversation).toEqual({ notes: "", turns: [] });
  });
});

/** A fake of every port, written against the interfaces: this block fails to compile if they change. */
function fakePorts(seen: string[]) {
  const session = Session.parse({ ...SESSION_INPUT, status: "active" });
  const page = PageView.parse({ url: "about:blank", title: "" });
  const delta = ModelDelta.parse({ session_id: "s", ts: 0, kind: "model_delta", text: "hi" });
  const store: Store = {
    createSession: async (projectRoot) => Session.parse({ ...SESSION_INPUT, project_root: projectRoot }),
    saveSession: async (s) => {
      seen.push(`save ${s.id}`);
    },
    loadSession: async (sessionId) => {
      throw new SessionNotFoundError(sessionId);
    },
    listSessions: async (_projectRoot, limit) => (limit === 0 ? [] : [session]),
    search: async (_projectRoot, query) => [[session.id, query]],
  };
  const board: BoardStore = {
    claim: async (_sessionId, _stepId, owner) => owner,
    release: async () => {},
    owners: async () => ({ s1: "coder-1" }),
  };
  const bus: EventBus = {
    publish: async (event) => {
      seen.push(event.kind);
    },
    subscribe: async function* () {
      yield delta;
    },
  };
  const executor: Executor = {
    run: async (cmd, policy, background, onOutput) => {
      onOutput?.("line\n");
      return CommandResult.parse({ exit_code: background ? null : 0, stdout: cmd.cwd, stderr: policy.mode });
    },
    jobOutput: async (jobId, sinceLine) =>
      CommandResult.parse({ exit_code: sinceLine ?? 0, stdout: jobId, stderr: "" }),
    jobStop: async (jobId) => CommandResult.parse({ exit_code: 0, stdout: jobId, stderr: "" }),
  };
  const renderer: Renderer = {
    show: async () => {},
    ask: async (questions) =>
      questions.map((_q, index) => Answer.parse({ question_index: index, values: [] })),
    approve: async (call, reason) => Approval.parse({ allow: call.name === reason }),
  };
  const browser: Browser = {
    open: async (url) => PageView.parse({ url, title: "" }),
    click: async () => page,
    type: async (_target, _text, submit) => PageView.parse({ url: "about:blank", title: String(submit) }),
    scroll: async (pixels) => PageView.parse({ url: "about:blank", title: String(pixels) }),
    back: async () => page,
    view: async () => page,
    read: async () => "text",
    close: async () => {},
  };
  const browsers: BrowserFactory = {
    newBrowser: async () => browser,
    close: async () => {},
  };
  const apple: AppleBuilder = {
    build: async (platform, action, scheme) =>
      AppleBuildResult.parse({ ok: true, platform, action, scheme: scheme ?? "App" }),
    screenshot: async (platform, device, dark) =>
      AppleScreen.parse({
        platform,
        device: device ?? "Mac",
        dark: dark ?? false,
        image: { type: "image", media_type: "image/png", data_b64: "" },
      }),
    close: async () => {},
  };
  return { store, board, bus, executor, renderer, browser, browsers, apple };
}

describe("port interfaces", () => {
  it("can be implemented and called as ports.py's Protocols", async () => {
    const seen: string[] = [];
    const ports = fakePorts(seen);
    const cmd = Command.parse({ cwd: "/repo" });
    const policy = SandboxPolicy.parse({});

    // The class half of test_store_missing_session_raises: the error is a SessionNotFoundError.
    await expect(ports.store.loadSession("nope")).rejects.toBeInstanceOf(SessionNotFoundError);
    expect(await ports.store.listSessions("/p")).toHaveLength(1);
    expect(await ports.store.listSessions("/p", 0)).toEqual([]);
    expect(await ports.store.search("/p", "cookie", 5)).toEqual([["x", "cookie"]]);
    expect(await ports.board.claim("s", "s1", "coder-1")).toBe("coder-1");
    expect(await ports.board.owners("s")).toEqual({ s1: "coder-1" });

    const received: Event[] = [];
    for await (const event of ports.bus.subscribe("s")) {
      received.push(event);
    }
    expect(received.map((event) => event.kind)).toEqual(["model_delta"]);

    expect((await ports.executor.run(cmd, policy)).exit_code).toBe(0);
    expect((await ports.executor.run(cmd, policy, false, (text) => seen.push(text))).exit_code).toBe(0);
    expect((await ports.executor.run(cmd, policy, true, (text) => seen.push(text))).exit_code).toBeNull();
    expect((await ports.executor.jobOutput("job-1")).stdout).toBe("job-1");
    expect((await ports.executor.jobOutput("job-1", 3)).exit_code).toBe(3);
    expect(seen).toEqual(["line\n", "line\n"]);

    expect((await ports.browser.type("css=input", "hi", true)).title).toBe("true");
    expect(await (await ports.browsers.newBrowser([1280, 800])).read()).toBe("text");
    expect(await (await ports.browsers.newBrowser()).read()).toBe("text");
    expect((await ports.apple.build("ios", "test")).scheme).toBe("App");
    expect((await ports.apple.screenshot("macos")).device).toBe("Mac");
    expect((await ports.apple.screenshot("ios", "iPhone 17", true)).dark).toBe(true);
  });

  it("have the types of ports.py", () => {
    expectTypeOf<Awaited<ReturnType<Store["loadSession"]>>>().toEqualTypeOf<Session>();
    expectTypeOf<Awaited<ReturnType<Store["search"]>>>().toEqualTypeOf<[string, string][]>();
    expectTypeOf<Awaited<ReturnType<BoardStore["owners"]>>>().toEqualTypeOf<Record<string, string>>();
    expectTypeOf<Parameters<EventBus["publish"]>[0]>().toEqualTypeOf<Event>();
    expectTypeOf<Awaited<ReturnType<Executor["jobStop"]>>>().toEqualTypeOf<CommandResult>();
    expectTypeOf<Awaited<ReturnType<Renderer["ask"]>>>().toEqualTypeOf<Answer[]>();
    expectTypeOf<Awaited<ReturnType<Browser["read"]>>>().toEqualTypeOf<string>();
    expectTypeOf<Awaited<ReturnType<BrowserFactory["newBrowser"]>>>().toEqualTypeOf<Browser>();
    expectTypeOf<Awaited<ReturnType<AppleBuilder["screenshot"]>>>().toEqualTypeOf<AppleScreen>();
  });
});
