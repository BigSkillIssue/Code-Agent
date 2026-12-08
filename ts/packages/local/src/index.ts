// Placeholder of the local package (card U04); store, executor and renderers arrive with later cards.
import { CORE_PACKAGE } from "@forge/core";

/** Package name of the local implementations of the core ports. */
export const LOCAL_PACKAGE = "@forge/local";

/** Returns this package and the packages it builds on, outermost first. */
export function packageChain(): readonly string[] {
  return [LOCAL_PACKAGE, CORE_PACKAGE];
}
