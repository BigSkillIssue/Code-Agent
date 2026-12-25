// `forge app check` (Python: app_checks.py::check_app): the fixed gates a product passes before it is reviewed
// and hosted. Manifest, secrets and lockfiles, then the Python services (gates-python.ts) and the web clients
// (gates-web.ts); every failed gate names its fix. The report is bound to the commit it was made on.
import { join } from "node:path";
import {
  AppCheckReport,
  type AppManifest,
  type Executor,
  failed,
  formatReportJson,
  type GateResult,
  loadManifest,
  MANIFEST,
  npmLockProblems,
  pyStrip,
  REPORT_PATH,
  type SandboxPolicy,
  secretsOutput,
} from "@forge/core";
import { writeBelow } from "../runtime/nofollow.js";
import { scanSecrets } from "../runtime/secret-scan.js";
import { type AppDeps, Checker, isFile } from "./checker.js";
import { pythonGates } from "./gates-python.js";
import { readJsonText, webGate, webServices } from "./gates-web.js";

/** How long the git questions about the commit may take. */
const GIT_TIMEOUT_S = 30;

/** Runs every gate of the product in `root`; `databaseUrl` replaces the throwaway PostgreSQL. */
export async function checkApp(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  options: { databaseUrl?: string | null; onGate?: (gate: GateResult) => void; deps?: AppDeps } = {},
): Promise<AppCheckReport> {
  const checker = new Checker(root, executor, policy, options.onGate, options.deps ?? {});
  const before = await head(checker);
  const manifest = await loadManifest(root);
  if (Array.isArray(manifest)) {
    const problems = manifest.map((p) => `${p.field || MANIFEST}: ${p.message}`).join("\n");
    const summary = `${MANIFEST} has ${manifest.length} problem(s)`;
    checker.record("manifest", "failed", summary, { fix: `fix ${MANIFEST}`, output: problems });
  } else {
    checker.record("manifest", "passed", `${MANIFEST} is valid`);
    await secretsGate(checker);
    await lockfilesGate(checker, manifest);
    await pythonGates(checker, manifest, options.databaseUrl ?? null);
    for (const service of await webServices(root, manifest)) {
      await webGate(checker, service);
    }
  }
  const dirty = await isDirty(checker, before);
  return AppCheckReport.parse({
    ok: checker.gates.every((gate) => gate.status !== "failed"),
    commit: before ?? "",
    dirty,
    checked_at: checker.wallClock(),
    gates: checker.gates,
  });
}

/** No key, token or private key in the product's files. */
async function secretsGate(checker: Checker): Promise<void> {
  const findings = await scanSecrets(checker.root);
  if (findings.length === 0) {
    checker.record("secrets", "passed", "no secrets in the files");
    return;
  }
  const fix =
    "remove them (and from git history if committed), rotate them, list their names under " +
    `\`secrets\` in ${MANIFEST} and set the values in Forge Web`;
  checker.record("secrets", "failed", `${findings.length} secret(s) in the files`, {
    fix,
    output: secretsOutput(findings),
  });
}

/** Every service pins its packages in a lockfile. */
async function lockfilesGate(checker: Checker, manifest: AppManifest): Promise<void> {
  const missing: string[] = [];
  for (const service of manifest.services) {
    const folder = join(checker.root, service.root);
    if ((await isFile(join(folder, "pyproject.toml"))) && !(await isFile(join(folder, "uv.lock")))) {
      missing.push(`${service.root}/uv.lock is missing (run \`uv lock\` in ${service.root})`);
    }
    if (await isFile(join(folder, "package.json"))) {
      const lockPath = join(folder, "package-lock.json");
      const pkg = await readJsonText(checker.root, join(folder, "package.json"));
      const lock = (await isFile(lockPath)) ? await readJsonText(checker.root, lockPath) : null;
      missing.push(...npmLockProblems(service.root, pkg, lock));
    }
  }
  if (missing.length > 0) {
    checker.record("lockfiles", "failed", "lockfiles are missing or out of date", {
      fix: "make and commit the lockfiles named below",
      output: missing.join("\n"),
    });
  } else {
    checker.record("lockfiles", "passed", "every service is locked");
  }
}

/** The commit that is checked out, null when git does not say. */
async function head(checker: Checker): Promise<string | null> {
  const result = await checker.run(["git", "rev-parse", "HEAD"], checker.root, GIT_TIMEOUT_S);
  return failed(result) ? null : pyStrip(result.stdout);
}

/** Whether the gates may have seen anything else than the commit `before`, which was there when they began. */
async function isDirty(checker: Checker, before: string | null): Promise<boolean> {
  if (before === null || (await head(checker)) !== before) {
    return true; // another commit came during the gates: some of them have run on that one
  }
  const status = await checker.run(["git", "status", "--porcelain"], checker.root, GIT_TIMEOUT_S);
  // Without an answer nobody knows that the tree is clean, so the report must not claim it.
  return failed(status) || pyStrip(status.stdout) !== "";
}

/** Writes the report to `.forge/out/app/checks.json` in the product, never through a link; its path. */
export async function saveReport(root: string, report: AppCheckReport): Promise<string> {
  const path = join(root, ...REPORT_PATH.split("/"));
  await writeBelow(root, path, formatReportJson(report));
  return path;
}
