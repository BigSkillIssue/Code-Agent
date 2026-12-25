// The listing's zod models against contracts/schemas/structured/apple_listing.*.json, exported from pydantic
// (card U41c, decision 2). They live in src/factory, so test/models/contracts.test.ts, which holds the models of
// src/models against its four groups of contracts, does not cover them; its comparison is used here.
import { readdirSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { z } from "zod";
import { AgeRating, ListingDraft, PrivacyAnswer, StoreListing } from "../../src/factory/store-listing.js";
import { CONTRACTS_DIR, field, isJsonObject, type Json, readJson, toJson } from "../models/json-shape.js";
import { normalizeSchema, topLevelDefaults } from "../models/schema-normalize.js";
import { factorySchema } from "./schema-shape.js";
import { BASE } from "./store-listing-data.js";

const FOLDER = join(CONTRACTS_DIR, "schemas", "structured");
const PREFIX = "apple_listing.";
const URLS = ["support_url", "marketing_url", "privacy_policy_url"];

const CASES = Object.entries({ AgeRating, ListingDraft, PrivacyAnswer, StoreListing }).map(
  ([name, schema]) => ({ name, schema, contract: readJson(join(FOLDER, `${PREFIX}${name}.json`)) }),
);

// The least each model accepts
const REQUIRED: Readonly<Record<string, unknown>> = {
  AgeRating: {},
  ListingDraft: BASE,
  PrivacyAnswer: { data_type: "x" },
  StoreListing: BASE,
};

/** The JSON Schema zod writes, in input mode (as pydantic's validation mode). */
function zodJson(schema: z.ZodType): Json {
  return factorySchema(z.toJSONSchema(schema, { io: "input" }) as Json);
}

/**
 * The schema with the URLs' patterns replaced by a mark. JavaScript's \S is not Rust's, so the two regexes must
 * differ as texts; store-listing-problems.test.ts checks that they accept the same.
 */
function withoutUrlPatterns(schema: Json): Json {
  const properties = field(schema, "properties");
  if (!isJsonObject(schema) || !isJsonObject(properties)) {
    return schema;
  }
  const marked = Object.entries(properties).map(([name, prop]): [string, Json] =>
    URLS.includes(name) && isJsonObject(prop) && typeof field(prop, "pattern") === "string"
      ? [name, { ...prop, pattern: "<url>" }]
      : [name, prop],
  );
  return { ...schema, properties: Object.fromEntries(marked) };
}

describe("contracts/schemas/structured/apple_listing.*", () => {
  it("has exactly the four models of this file", () => {
    const files = readdirSync(FOLDER).filter((name) => name.startsWith(PREFIX));
    expect(files.sort()).toEqual(CASES.map(({ name }) => `${PREFIX}${name}.json`).sort());
  });

  it.each(CASES)("$name: zod accepts what the contract describes", ({ schema, contract }) => {
    const ours = normalizeSchema(withoutUrlPatterns(zodJson(schema)));
    expect(ours).toEqual(normalizeSchema(withoutUrlPatterns(contract)));
  });

  it.each(CASES)("$name: a missing field gets the contract's default", ({ name, schema, contract }) => {
    // Read from a parsed value: zod leaves the default out of the input schema of a field it converts first, as
    // the lax booleans are.
    const parsed = toJson(schema.parse(REQUIRED[name]));
    const defaults = Object.entries(topLevelDefaults(contract));
    expect(defaults.length).toBeGreaterThan(0);
    for (const [key, value] of defaults) {
      expect(field(parsed, key), `${name}.${key}`).toEqual(value);
    }
  });
});
