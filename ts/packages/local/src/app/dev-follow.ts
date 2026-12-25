// `forge app dev` (Python: app_dev.py::run_dev, follow, wait_healthy): every service's output in one stream
// until the caller aborts or a service ends, and the wait until the services answer their health paths.
import {
  type AppManifest,
  appUrl,
  DEV_POLL_MS,
  DEV_READY_TIMEOUT_MS,
  type Executor,
  healthUrl,
  pySplitlines,
  type SandboxPolicy,
  type Show,
} from "@forge/core";
import type { AppDeps } from "./checker.js";
import { type Product, type Running, withRunningProduct } from "./dev-run.js";

/** How long one health request may take. */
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
  while (!signal.aborted) {
    for (const service of running) {
      const result = await executor.jobOutput(service.jobId, service.line);
      for (const line of pySplitlines(result.stdout)) {
        show(`[${service.name}] ${line}`);
      }
      service.line = result.total_lines ?? service.line;
      if (result.exit_code !== null) {
        show(`[${service.name}] stopped (exit ${result.exit_code}); stopping everything`);
        return 1;
      }
    }
    await pause(DEV_POLL_MS, signal);
  }
  return 0;
}

/** Whether one GET answers below 500; a refused connection or a timeout is "not ready yet". */
async function answers(get: typeof fetch, url: string, signal: AbortSignal | undefined): Promise<boolean> {
  const timeout = AbortSignal.timeout(REQUEST_TIMEOUT_MS);
  try {
    const response = await get(url, {
      // A service that redirects is up; its target may be any host, which a health check must not ask.
      redirect: "manual",
      signal: signal ? AbortSignal.any([timeout, signal]) : timeout,
    });
    // Only the status matters: drop the body, which a starting server may never end.
    await response.body?.cancel().catch(() => undefined);
    return response.status < 500;
  } catch {
    return false;
  }
}

/**
 * Waits until every service answers its health path on 127.0.0.1, one after the other, within one deadline;
 * false when the deadline passes or `signal` aborts. Each service is asked at least once.
 */
export async function waitHealthy(
  manifest: AppManifest,
  options: { timeoutMs?: number; pollMs?: number; signal?: AbortSignal; fetch?: typeof fetch } = {},
): Promise<boolean> {
  const { signal } = options;
  const deadline = performance.now() + (options.timeoutMs ?? DEV_READY_TIMEOUT_MS);
  const get = options.fetch ?? fetch;
  for (const service of manifest.services) {
    const url = healthUrl(service);
    for (;;) {
      if (signal?.aborted) {
        return false;
      }
      if (await answers(get, url, signal)) {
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
