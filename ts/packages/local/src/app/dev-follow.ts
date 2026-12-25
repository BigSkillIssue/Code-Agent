// `forge app dev` (Python: app_dev.py::run_dev, follow, wait_healthy): every service's output in one stream
// until the caller aborts or a service ends, and the wait until the services answer their health paths.
import { get } from "node:http";
import {
  type AppManifest,
  appUrl,
  DEV_POLL_MS,
  DEV_READY_TIMEOUT_MS,
  type Executor,
  healthUrl,
  type SandboxPolicy,
  type Show,
} from "@forge/core";
import type { AppDeps } from "./checker.js";
import { type Product, type Running, withRunningProduct } from "./dev-run.js";

/** How long one health request may take in all. */
const REQUEST_TIMEOUT_MS = 2000;

/** Waits `ms`, or less when `signal` aborts; never throws. */
function pause(ms: number, signal: AbortSignal | undefined): Promise<void> {
  return new Promise((resolve) => {
    if (signal?.aborted) {
      resolve();
      return;
    }
    const done = (): void => {
      clearTimeout(timer);
      signal?.removeEventListener("abort", done);
      resolve();
    };
    const timer = setTimeout(done, ms);
    signal?.addEventListener("abort", done, { once: true });
  });
}

/** Runs the product until `signal` aborts (0) or it cannot start or a service ends (1). */
export async function runDev(
  root: string,
  executor: Executor,
  policy: SandboxPolicy,
  show: Show,
  signal: AbortSignal,
  options: { databaseUrl?: string | null; deps?: AppDeps } = {},
): Promise<number> {
  const run = async (product: Product | null): Promise<number> => {
    if (product === null) {
      return signal.aborted ? 0 : 1;
    }
    show(`open ${appUrl(product.manifest)} (ctrl+c stops everything)`);
    return follow(executor, product.services, show, signal);
  };
  return withRunningProduct(root, executor, policy, show, run, { ...options, signal });
}

/** Shows new output of every service until `signal` aborts (0) or a service ends (1). */
async function follow(
  executor: Executor,
  running: Running[],
  show: Show,
  signal: AbortSignal,
): Promise<number> {
  const unreadable = new Set<Running>();
  while (!signal.aborted) {
    let more = false;
    for (const service of running) {
      const { exitCode, left } = await showNew(executor, service, show, unreadable);
      if (left) {
        more = true; // also for a service that has stopped: first the rest of its log
      } else if (exitCode !== null) {
        show(`[${service.name}] stopped (exit ${exitCode}); stopping everything`);
        return 1;
      }
    }
    if (!more) {
      await pause(DEV_POLL_MS, signal);
    }
  }
  return 0;
}

/**
 * Shows the next lines of a service's log, as many as one answer holds; its exit code and whether there are more
 * already. A log that cannot be read is told once (`unreadable` keeps for whom).
 */
async function showNew(
  executor: Executor,
  service: Running,
  show: Show,
  unreadable: Set<Running>,
): Promise<{ exitCode: number | null; left: boolean }> {
  const result = await executor.jobOutput(service.jobId, service.line);
  const { exit_code: exitCode, total_lines: total } = result;
  if (total === null) {
    if (!unreadable.has(service)) {
      unreadable.add(service);
      show(`[${service.name}] ${result.stderr}`);
    }
    return { exitCode, left: false };
  }
  if (total < service.line) {
    service.line = 0; // the log was emptied and begins anew
    return { exitCode, left: total > 0 };
  }
  if (total > service.line) {
    // Split at "\n" only and with every blank line, so that the lines shown are the lines counted.
    const lines = result.stdout.split("\n");
    service.line += lines.length;
    for (const line of lines) {
      show(`[${service.name}] ${line}`);
    }
  }
  return { exitCode, left: service.line < total };
}

/** The status of one GET with node:http: `fetch` refuses ports a manifest may name, such as 6000 or 10080. */
function statusOf(url: string, signal: AbortSignal): Promise<number> {
  return new Promise((resolve, reject) => {
    // Its own connection, closed at once: only the status matters, and a starting server may never end the body.
    const request = get(url, { agent: false, headers: { accept: "*/*" }, signal }, (response) => {
      response.on("error", () => undefined); // the body that is cut off here
      resolve(response.statusCode ?? 500);
      request.destroy();
    });
    request.on("error", reject);
    // An answer that switches protocols ends in neither of the two.
    request.on("close", () => reject(new Error("no answer")));
  });
}

/** The status of one GET with the `fetch` a caller gave. */
async function statusWith(fetchIt: typeof fetch, url: string, signal: AbortSignal): Promise<number> {
  // A service that redirects is up; its target may be any host, which a health check must not ask.
  const response = await fetchIt(url, { redirect: "manual", signal });
  await response.body?.cancel().catch(() => undefined);
  return response.status;
}

/** Whether one GET answers below 500; a refused connection, a timeout or no HTTP is "not ready yet". */
async function answers(
  url: string,
  signal: AbortSignal | undefined,
  fetchIt: typeof fetch | undefined,
): Promise<boolean> {
  // For the whole request: a limit on silence would wait for ever on a server that sends a byte now and then.
  const timeout = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
  const either = signal ? AbortSignal.any([timeout, signal]) : timeout;
  try {
    return (await (fetchIt ? statusWith(fetchIt, url, either) : statusOf(url, either))) < 500;
  } catch {
    return false;
  }
}

/**
 * Waits until every service answers its health path on 127.0.0.1, one after the other, within one deadline;
 * false when the deadline passes or `signal` aborts. Each service is asked at least once, with node:http unless a
 * `fetch` is given.
 */
export async function waitHealthy(
  manifest: AppManifest,
  options: { timeoutMs?: number; pollMs?: number; signal?: AbortSignal; fetch?: typeof fetch } = {},
): Promise<boolean> {
  const { signal } = options;
  const deadline = performance.now() + (options.timeoutMs ?? DEV_READY_TIMEOUT_MS);
  for (const service of manifest.services) {
    const url = healthUrl(service);
    for (;;) {
      if (signal?.aborted) {
        return false;
      }
      if (await answers(url, signal, options.fetch)) {
        break;
      }
      if (performance.now() > deadline) {
        return false;
      }
      await pause(options.pollMs ?? DEV_POLL_MS, signal);
    }
  }
  return true;
}
