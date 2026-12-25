// The one function of pako that Forge uses. pako ships no types, and @types/pako is not on the package list
// (AGENTS.md). No exported signature of the core names pako, so the packages built on it need no copy of this.
declare module "pako" {
  /** The data in zlib format, compressed as zlib 1.3 does at the same level. */
  export function deflate(data: Uint8Array, options: { readonly level: 9 }): Uint8Array;
}
