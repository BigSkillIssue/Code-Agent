// Test helper (no tests here): contracts/golden/apple/listing.json (its README says what each group holds) and how
// the store-listing tests read what a model refuses.
import { readFileSync } from "node:fs";
import { join } from "node:path";
import type { z } from "zod";
import { type ListingProblem, listingProblems } from "../../src/factory/store-listing.js";
import { REPO_ROOT } from "./golden-data.js";

/** One pydantic error of a refused input. */
export interface GoldenError {
  readonly loc: (string | number)[];
  readonly msg: string;
  readonly type: string;
}

/** An accepted listing: the text `save_listing` writes, and the compact text Forge Web keeps. */
export interface ValidCase {
  readonly name: string;
  readonly input: unknown;
  readonly listing_json: string;
  readonly compact_json?: string;
}

/** A refused listing: its errors in pydantic's order, and the one line Forge Web shows. */
export interface InvalidCase {
  readonly name: string;
  readonly input: unknown;
  readonly errors: GoldenError[];
  readonly problems: string;
}

/** What a value becomes in a boolean field, or why it is refused. */
export interface BooleanCase {
  readonly value: unknown;
  readonly result?: boolean;
  readonly error?: { readonly msg: string; readonly type: string };
}

/** A draft, and the store listing made of it; or the draft's errors. */
export interface DraftCase {
  readonly name: string;
  readonly input: unknown;
  readonly draft_json?: string;
  readonly store_json?: string;
  readonly errors?: GoldenError[];
}

/** contracts/golden/apple/listing.json. */
export interface GoldenListing {
  readonly facts: {
    readonly age_rating_fields: { name: string; kind: "boolean" | "frequency"; default: string | boolean }[];
    readonly categories: string[];
    readonly frequencies: string[];
    readonly url_pattern: string;
    readonly listing_fields: string[];
    readonly draft_fields: string[];
  };
  readonly valid: ValidCase[];
  readonly invalid: InvalidCase[];
  readonly booleans: BooleanCase[];
  readonly drafts: DraftCase[];
}

/** The golden data, parsed. */
export const GOLDEN = JSON.parse(
  readFileSync(join(REPO_ROOT, "contracts", "golden", "apple", "listing.json"), "utf8"),
) as GoldenListing;

/** The three required fields, valid (BASE in scripts/export_golden_apple_listing.py). */
export const BASE = { name: "Tally", description: "Count things.", primary_category: "PRODUCTIVITY" };

/** What `schema` finds wrong with `data`, through listingProblems; fails the test when the data is accepted. */
export function problemsOf(schema: z.ZodType, data: unknown): ListingProblem[] {
  const result = schema.safeParse(data);
  if (result.success) {
    throw new Error("the input was accepted but should not be");
  }
  return listingProblems(result.error);
}

/** The golden errors as listingProblems gives them: pydantic's `type` is shown nowhere and not ported. */
export function withoutType(errors: readonly GoldenError[]): ListingProblem[] {
  return errors.map(({ loc, msg }) => ({ loc, msg }));
}
