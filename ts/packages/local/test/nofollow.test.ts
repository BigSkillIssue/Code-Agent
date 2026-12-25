// Port of tests/test_nofollow.py (src/forge/runtime/nofollow.py): reading and writing below a trusted folder
// without following a link on the way. All seven Python tests are here; Python skips the link tests on
// Windows (`can_symlink`), these skip them only where links cannot be made. Added: concurrent writers making
// the same folders, `..` that stays inside, the target file as a link for each operation, the base itself
// as a link, no temp file after a failure, the default mode, and a Windows junction.
import { execFileSync } from "node:child_process";
import {
  accessSync,
  chmodSync,
  closeSync,
  constants,
  lstatSync,
  mkdirSync,
  readdirSync,
  readFileSync,
  readlinkSync,
  statSync,
  symlinkSync,
  writeFileSync,
  writeSync,
} from "node:fs";
import { join, sep } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { LinkError, openBelow, readBelow, symlinkBelow, unlinkBelow, writeBelow } from "../src/index.js";
import { canSymlink } from "./support/links.js";
import { makeRoot, removeRoot } from "./support/processes.js";

const WINDOWS = process.platform === "win32";
const CAN_SYMLINK = canSymlink();
const LINK_CODES = ["ELOOP", "ENOTDIR", "EMLINK"];
const bytes = (text: string): Buffer => Buffer.from(text, "utf8");

/** The error a promise rejects with (fails the test when it resolves). */
async function failure(promise: Promise<unknown>): Promise<Error & { code?: string }> {
  try {
    await promise;
  } catch (error) {
    return error as Error & { code?: string };
  }
  throw new Error("expected the call to fail");
}

/** Asserts that a promise rejects with a LinkError for a link (not for leaving the base). */
async function expectLinkError(promise: Promise<unknown>): Promise<void> {
  const error = await failure(promise);
  expect(error).toBeInstanceOf(LinkError);
  expect(error.name).toBe("LinkError");
  expect(LINK_CODES).toContain(error.code);
}

/** Names in a folder, sorted. */
function names(folder: string): string[] {
  return readdirSync(folder).sort();
}

let tmp = "";

beforeEach(() => {
  tmp = makeRoot("forge-nofollow-");
});

afterEach(() => {
  removeRoot(tmp);
});

describe("writeBelow", () => {
  it("makes folders and replaces atomically", async () => {
    // Python: test_write_makes_folders_and_replaces_atomically.
    const target = join(tmp, "a", "b", "c.txt");
    await writeBelow(tmp, target, bytes("one"));
    await writeBelow(tmp, target, bytes("two"));
    expect(readFileSync(target, "utf8")).toBe("two");
    expect(names(join(tmp, "a", "b"))).toEqual(["c.txt"]); // no temp file left
  });

  it("writes a string as UTF-8", async () => {
    await writeBelow(tmp, join(tmp, "u.txt"), "grüße");
    expect(readFileSync(join(tmp, "u.txt"))).toEqual(bytes("grüße"));
  });

  it("lets concurrent writers make the same new folders", async () => {
    const folder = join(tmp, "new", "deep", "er");
    const writes = Array.from({ length: 20 }, (_, i) =>
      writeBelow(tmp, join(folder, `f${i}.txt`), bytes(`${i}`)),
    );
    await Promise.all(writes);
    expect(names(folder)).toEqual(Array.from({ length: 20 }, (_, i) => `f${i}.txt`).sort());
    expect(readFileSync(join(folder, "f7.txt"), "utf8")).toBe("7");
  });

  it("lets concurrent writers replace the same file whole", async () => {
    const target = join(tmp, "same", "x.txt");
    const contents = Array.from({ length: 10 }, (_, i) => `${i}`.repeat(1000));
    await Promise.all(contents.map((text) => writeBelow(tmp, target, bytes(text))));
    expect(contents).toContain(readFileSync(target, "utf8"));
    expect(names(join(tmp, "same"))).toEqual(["x.txt"]);
  });

  it("leaves no temp file when the replace fails", async () => {
    // A folder in the target's place: the rename of the temp file over it fails.
    mkdirSync(join(tmp, "taken"));
    writeFileSync(join(tmp, "taken", "inside.txt"), "x");
    const error = await failure(writeBelow(tmp, join(tmp, "taken"), bytes("data")));
    expect(error).not.toBeInstanceOf(LinkError);
    expect(names(tmp)).toEqual(["taken"]);
    expect(names(join(tmp, "taken"))).toEqual(["inside.txt"]);
  });
});

describe("append and read", () => {
  it("appends and reads back", async () => {
    // Python: test_append_and_read.
    const target = join(tmp, "log", "x.log");
    await writeBelow(tmp, target, bytes("a\n"), { append: true });
    await writeBelow(tmp, target, bytes("b\n"), { append: true });
    expect(await readBelow(tmp, target)).toEqual(bytes("a\nb\n"));
    await expect(readBelow(tmp, join(tmp, "missing.txt"))).rejects.toMatchObject({ code: "ENOENT" });
    await expect(readBelow(tmp, join(tmp, "nowhere", "x.txt"))).rejects.toMatchObject({ code: "ENOENT" });
    expect(names(tmp)).toEqual(["log"]); // reading makes no folders
  });

  it("openBelow makes folders for O_CREAT and gives a file descriptor", async () => {
    const target = join(tmp, "jobs", "j1.log");
    const fd = await openBelow(tmp, target, constants.O_WRONLY | constants.O_CREAT | constants.O_APPEND);
    try {
      writeSync(fd, "logged\n");
    } finally {
      closeSync(fd);
    }
    expect(readFileSync(target, "utf8")).toBe("logged\n");
    await expect(openBelow(tmp, join(tmp, "none", "x.log"), constants.O_RDONLY)).rejects.toMatchObject({
      code: "ENOENT",
    });
  });
});

describe("paths outside the base", () => {
  it("refuses them", async () => {
    // Python: test_paths_outside_the_base_are_refused. Node's join would remove `..`, so it is spelled out.
    const base = join(tmp, "base");
    mkdirSync(base);
    for (const path of [join(tmp, "elsewhere.txt"), `${base}${sep}..${sep}elsewhere.txt`]) {
      const error = await failure(writeBelow(base, path, bytes("x")));
      expect(error).toBeInstanceOf(LinkError);
      expect(error.code).toBe("EXDEV");
      expect(error.message).toMatch(/ is outside /);
    }
    expect(names(tmp)).toEqual(["base"]);
  });

  it("refuses `..` even when it leads back inside", async () => {
    // Python's _parts drops every candidate with a `..` part; the check is lexical.
    const inside = `${tmp}${sep}a${sep}..${sep}b.txt`;
    const error = await failure(writeBelow(tmp, inside, bytes("x")));
    expect(error).toBeInstanceOf(LinkError);
    expect(error.code).toBe("EXDEV");
    expect(names(tmp)).toEqual([]);
  });

  it("refuses reads, opens and unlinks outside too", async () => {
    const base = join(tmp, "base");
    mkdirSync(base);
    writeFileSync(join(tmp, "secret.txt"), "secret");
    const outside = join(tmp, "secret.txt");
    // Started one by one: a rejection nobody waits for yet counts as unhandled.
    for (const call of [
      () => readBelow(base, outside),
      () => openBelow(base, outside, constants.O_RDONLY),
      () => unlinkBelow(base, outside),
    ]) {
      const error = await failure(call());
      expect(error).toBeInstanceOf(LinkError);
      expect(error.code).toBe("EXDEV");
    }
    expect(readFileSync(outside, "utf8")).toBe("secret");
  });
});

describe.skipIf(WINDOWS)("file modes (skipped on Windows: POSIX file modes)", () => {
  it("a rewrite keeps the mode and can set the execute bits", async () => {
    // Python: test_a_rewrite_keeps_the_mode_and_can_set_the_execute_bits.
    const script = join(tmp, "run.sh");
    writeFileSync(script, "#!/bin/sh\n");
    chmodSync(script, 0o750);
    await writeBelow(tmp, script, bytes("#!/bin/sh\necho hi\n"));
    expect(mode(script)).toBe(0o750);
    await writeBelow(tmp, script, bytes("x"), { executable: false });
    expect(mode(script)).toBe(0o640);
    await writeBelow(tmp, script, bytes("y"), { executable: true });
    expect(mode(script)).toBe(0o750); // x for each r: 0o640 | 0o440 >> 2
    await writeBelow(tmp, join(tmp, "new.sh"), bytes("x"), { executable: true });
    expect(() => accessSync(join(tmp, "new.sh"), constants.X_OK)).not.toThrow();
  });

  it("a new file gets the default mode", async () => {
    writeFileSync(join(tmp, "reference.txt"), "x");
    await writeBelow(tmp, join(tmp, "new.txt"), bytes("x"));
    expect(mode(join(tmp, "new.txt"))).toBe(mode(join(tmp, "reference.txt")));
  });

  it("appending keeps the mode", async () => {
    const log = join(tmp, "x.log");
    writeFileSync(log, "a\n");
    chmodSync(log, 0o600);
    await writeBelow(tmp, log, bytes("b\n"), { append: true });
    expect(mode(log)).toBe(0o600);
    expect(readFileSync(log, "utf8")).toBe("a\nb\n");
  });
});

describe.skipIf(!CAN_SYMLINK)("links (skipped: links cannot be made here)", () => {
  let base = "";
  let outside = "";

  beforeEach(() => {
    base = join(tmp, "base");
    outside = join(tmp, "outside");
    mkdirSync(base);
    mkdirSync(outside);
    writeFileSync(join(outside, "secret.txt"), "secret");
    symlinkSync(outside, join(base, "dir"), "dir");
    symlinkSync(join(outside, "secret.txt"), join(base, "file.txt"), "file");
  });

  /** The outside folder is as it was. */
  function outsideUntouched(): void {
    expect(names(outside)).toEqual(["secret.txt"]);
    expect(readFileSync(join(outside, "secret.txt"), "utf8")).toBe("secret");
  }

  it("a linked folder or file is never followed", async () => {
    // Python: test_a_linked_folder_or_file_is_never_followed.
    await expectLinkError(writeBelow(base, join(base, "dir", "new.txt"), bytes("pwned")));
    await expectLinkError(writeBelow(base, join(base, "file.txt"), bytes("pwned"), { append: true }));
    await expectLinkError(readBelow(base, join(base, "file.txt")));
    await expectLinkError(
      openBelow(base, join(base, "dir", "x.log"), constants.O_WRONLY | constants.O_CREAT),
    );
    outsideUntouched();
  });

  it("a linked folder deeper down is refused, also when it would be made", async () => {
    mkdirSync(join(base, "real"));
    symlinkSync(outside, join(base, "real", "inner"), "dir");
    await expectLinkError(writeBelow(base, join(base, "real", "inner", "more", "new.txt"), bytes("pwned")));
    await expectLinkError(writeBelow(base, join(base, "dir", "x.log"), bytes("pwned"), { append: true }));
    await expectLinkError(readBelow(base, join(base, "dir", "secret.txt")));
    await expectLinkError(unlinkBelow(base, join(base, "dir", "secret.txt")));
    outsideUntouched();
  });

  it("a replacing write puts a file in place of a linked file, never into its target", async () => {
    // Python renames the temp file over the link itself (os.replace), so this is no error there.
    await writeBelow(base, join(base, "file.txt"), bytes("mine"));
    expect(lstatSync(join(base, "file.txt")).isSymbolicLink()).toBe(false);
    expect(readFileSync(join(base, "file.txt"), "utf8")).toBe("mine");
    outsideUntouched();
  });

  it("a write through a dangling link creates nothing outside", async () => {
    symlinkSync(join(outside, "planted.txt"), join(base, "dangling.txt"), "file");
    await expectLinkError(writeBelow(base, join(base, "dangling.txt"), bytes("pwned"), { append: true }));
    await expectLinkError(
      openBelow(base, join(base, "dangling.txt"), constants.O_WRONLY | constants.O_CREAT),
    );
    outsideUntouched();
  });

  it("the base itself may be a link (as macOS /var is)", async () => {
    const alias = join(tmp, "alias");
    symlinkSync(base, alias, "dir");
    await writeBelow(alias, join(alias, "x", "via-alias.txt"), bytes("1"));
    await writeBelow(alias, join(base, "x", "via-real.txt"), bytes("2"));
    expect(names(join(base, "x"))).toEqual(["via-alias.txt", "via-real.txt"]);
    expect(await readBelow(alias, join(base, "x", "via-alias.txt"))).toEqual(bytes("1"));
  });

  it("unlink removes a link, not its target", async () => {
    // Python: test_unlink_removes_a_link_not_its_target.
    writeFileSync(join(tmp, "target.txt"), "keep");
    symlinkSync(join(tmp, "target.txt"), join(tmp, "link.txt"), "file");
    await unlinkBelow(tmp, join(tmp, "link.txt"));
    await unlinkBelow(tmp, join(tmp, "missing.txt"));
    expect(names(tmp)).not.toContain("link.txt");
    expect(readFileSync(join(tmp, "target.txt"), "utf8")).toBe("keep");
  });

  it("symlinkBelow replaces a file", async () => {
    // Python: test_symlink_below_replaces_a_file.
    writeFileSync(join(tmp, "a.txt"), "a");
    await writeBelow(tmp, join(tmp, "docs", "link"), bytes("old file"));
    await symlinkBelow(tmp, join(tmp, "docs", "link"), "../a.txt");
    // Windows stores the target with its own separator.
    expect(readlinkSync(join(tmp, "docs", "link")).replaceAll("\\", "/")).toBe("../a.txt");
    expect(readFileSync(join(tmp, "docs", "link"), "utf8")).toBe("a");
  });
});

it("unlinkBelow deletes a file and ignores a missing one", async () => {
  await writeBelow(tmp, join(tmp, "gone", "x.txt"), bytes("x"));
  await unlinkBelow(tmp, join(tmp, "gone", "x.txt"));
  await unlinkBelow(tmp, join(tmp, "gone", "x.txt"));
  await unlinkBelow(tmp, join(tmp, "never", "x.txt"));
  expect(names(join(tmp, "gone"))).toEqual([]);
});

it.skipIf(!WINDOWS)("a junction is refused like a link (skipped: Windows only, mklink /J)", async () => {
  const base = join(tmp, "base");
  const outside = join(tmp, "outside");
  mkdirSync(base);
  mkdirSync(outside);
  writeFileSync(join(outside, "secret.txt"), "secret");
  execFileSync("cmd.exe", ["/d", "/c", "mklink", "/J", join(base, "junction"), outside], { stdio: "ignore" });
  await expectLinkError(writeBelow(base, join(base, "junction", "new.txt"), bytes("pwned")));
  await expectLinkError(writeBelow(base, join(base, "junction", "x.log"), bytes("pwned"), { append: true }));
  await expectLinkError(readBelow(base, join(base, "junction", "secret.txt")));
  expect(names(outside)).toEqual(["secret.txt"]);
});

/** Permission bits of a file. */
function mode(path: string): number {
  return statSync(path).mode & 0o777;
}
