// The App Store listing's models and the names around it (card U41c; Python: apple_listing.py, and the constants of
// apple_flow.py and app_flow.py). Ports tests/test_apple_listing.py::test_the_listing_keeps_apples_limits and the
// model's part of ::test_after_the_approval_forge_drafts_the_listing_and_has_it_reviewed (the file's part is in
// packages/local/test/store-listing-files.test.ts); the other three tests there drive the dropped agent flow. The
// groups facts, valid, booleans and drafts of contracts/golden/apple/listing.json run here, `invalid` in
// store-listing-problems.test.ts. Expected API: test/factory/API-U41c.md.
import { describe, expect, it } from "vitest";
import {
  AGE_RATING_FIELDS,
  AgeRating,
  APPLE_OPTIONS,
  APPROVE,
  CATEGORIES,
  FREQUENCIES,
  GO_LIVE,
  GO_LIVE_OPTIONS,
  LIMITS,
  LISTING,
  ListingDraft,
  NOT_YET,
  OUT_DIR,
  PrivacyAnswer,
  SCREENS_DIR,
  SEND_BACK,
  StoreListing,
  screenFileName,
} from "../../src/factory/store-listing.js";
import * as core from "../../src/index.js";
import type { ApplePlatform } from "../../src/models/index.js";
import { BASE, GOLDEN, problemsOf, withoutType } from "./store-listing-data.js";

// DRAFT in tests/test_apple_listing.py
const DRAFT = {
  locale: "en-US",
  name: "Tally",
  subtitle: "Count anything with one tap",
  description: "Tally counts whatever you want: tap to add one, reset when you are done.",
  keywords: "counter,tally,count,clicker",
  promotional_text: "",
  copyright: "2026 Ada Lovelace",
  primary_category: "UTILITIES",
  age_rating: {},
  collects_data: false,
  privacy: [],
  notes: ["Add a support URL and a privacy policy URL."],
};

describe("the package entry", () => {
  it("exports the store listing from @forge/core", () => {
    expect(core.StoreListing).toBe(StoreListing);
    expect(core.ListingDraft).toBe(ListingDraft);
    expect(core.AgeRating).toBe(AgeRating);
    expect(core.PrivacyAnswer).toBe(PrivacyAnswer);
    expect(core.screenFileName).toBe(screenFileName);
    expect(core.LIMITS).toBe(LIMITS);
    expect(core.APPLE_OPTIONS).toBe(APPLE_OPTIONS);
  });
});

describe("the golden file", () => {
  it("has the cases these tests run", () => {
    expect(GOLDEN.valid).toHaveLength(39);
    expect(GOLDEN.invalid).toHaveLength(110);
    expect(GOLDEN.booleans).toHaveLength(52);
    expect(GOLDEN.drafts).toHaveLength(5);
  });
});

describe("Apple's limits", () => {
  it("accepts the draft of the Python test, with every age rating answer at its default", () => {
    // test_the_listing_keeps_apples_limits
    expect(StoreListing.parse(DRAFT).name).toBe("Tally");
    const fine = StoreListing.parse({ ...DRAFT, support_url: "https://example.com/help" });
    expect(fine.support_url).toBe("https://example.com/help");
    expect(fine.age_rating.violence_realistic).toBe("NONE");
    expect(fine.age_rating.gambling).toBe(false);
  });

  it.each([
    ["name", "T"],
    ["name", "x".repeat(31)],
    ["subtitle", "y".repeat(31)],
    ["keywords", "ä".repeat(51)], // 102 bytes: Apple counts bytes, not letters
    ["promotional_text", "z".repeat(171)],
    ["description", ""],
    ["support_url", "http://example.com"],
    ["locale", "english"],
    ["primary_category", "TOYS"],
  ])("refuses %s %j", (field, value) => {
    // test_the_listing_keeps_apples_limits
    const problems = problemsOf(StoreListing, { ...DRAFT, [field]: value });
    expect(problems.map((problem) => problem.loc)).toEqual([[field]]);
  });

  it("names the limits the web client shows, and the model holds exactly them", () => {
    expect(LIMITS).toEqual({
      name: 30,
      subtitle: 30,
      description: 4000,
      keywords: 100,
      promotional_text: 170,
      whats_new: 4000,
    });
    for (const [field, limit] of Object.entries(LIMITS)) {
      const with_ = (value: string) => StoreListing.safeParse({ ...BASE, [field]: value }).success;
      expect(with_("a".repeat(limit)), `${field} of ${limit}`).toBe(true);
      expect(with_("a".repeat(limit + 1)), `${field} of ${limit + 1}`).toBe(false);
    }
  });

  it("counts code points, not UTF-16 units, in every text but the keywords", () => {
    // len() in Python; an emoji is one code point, two UTF-16 units and four bytes
    const emoji = "\u{1f600}";
    for (const [field, limit] of [
      ["name", 30],
      ["subtitle", 30],
      ["description", 4000],
      ["promotional_text", 170],
      ["whats_new", 4000],
      ["copyright", 200],
    ] as const) {
      const with_ = (value: string) => StoreListing.safeParse({ ...BASE, [field]: value }).success;
      expect(with_(emoji.repeat(limit)), `${field} of ${limit}`).toBe(true);
      expect(with_(emoji.repeat(limit + 1)), `${field} of ${limit + 1}`).toBe(false);
    }
    expect(PrivacyAnswer.safeParse({ data_type: emoji.repeat(100) }).success).toBe(true);
    expect(PrivacyAnswer.safeParse({ data_type: emoji.repeat(101) }).success).toBe(false);
  });

  it("keeps white space as it is", () => {
    // measured with pydantic: nothing is stripped
    expect(StoreListing.parse({ ...BASE, name: "  " }).name).toBe("  ");
    expect(StoreListing.parse({ ...BASE, name: "ab\n" }).name).toBe("ab\n");
  });
});

describe("facts", () => {
  const { facts } = GOLDEN;

  it("has Python's categories and frequencies, in order", () => {
    expect(CATEGORIES).toEqual(facts.categories);
    expect(FREQUENCIES).toEqual(facts.frequencies);
  });

  it.each(facts.categories)("accepts the category %s as the first and the second", (category) => {
    const listing = StoreListing.parse({
      ...BASE,
      primary_category: category,
      secondary_category: category,
    });
    expect([listing.primary_category, listing.secondary_category]).toEqual([category, category]);
  });

  it("has Python's age rating questions with their defaults, in order", () => {
    expect(AGE_RATING_FIELDS).toEqual(facts.age_rating_fields.map(({ name }) => name));
    expect(Object.entries(AgeRating.parse({}))).toEqual(
      facts.age_rating_fields.map((field) => [field.name, field.default]),
    );
  });

  it("takes every frequency for a question about how often, and only booleans for the others", () => {
    for (const { name, kind } of facts.age_rating_fields) {
      for (const frequency of facts.frequencies) {
        const accepted = AgeRating.safeParse({ [name]: frequency }).success;
        expect(accepted, `${name}: ${frequency}`).toBe(kind === "frequency");
      }
      expect(AgeRating.safeParse({ [name]: true }).success, `${name}: true`).toBe(kind === "boolean");
    }
  });

  it("writes the fields in Python's order, whatever the order of the input", () => {
    const shuffled = { support_url: "", ...Object.fromEntries(Object.entries(BASE).reverse()) };
    expect(Object.keys(StoreListing.parse(shuffled))).toEqual(facts.listing_fields);
    expect(Object.keys(ListingDraft.parse(shuffled))).toEqual(facts.draft_fields);
  });
});

describe("valid listings", () => {
  it.each(GOLDEN.valid)("$name", ({ input, listing_json, compact_json }) => {
    const listing = StoreListing.parse(input);
    expect(JSON.stringify(listing, null, 2)).toBe(listing_json);
    if (compact_json !== undefined) {
      expect(JSON.stringify(listing)).toBe(compact_json);
    }
    // what was written is read back unchanged (the web server does so from its database)
    expect(StoreListing.parse(JSON.parse(listing_json))).toEqual(listing);
  });

  it("shares no default list or age rating between two listings", () => {
    const first = StoreListing.parse(BASE);
    first.notes.push("mine");
    first.privacy.push({ data_type: "x", purposes: [], linked_to_user: false, used_for_tracking: false });
    first.age_rating.gambling = true;
    const second = StoreListing.parse(BASE);
    expect(second.notes).toEqual([]);
    expect(second.privacy).toEqual([]);
    expect(second.age_rating.gambling).toBe(false);
    PrivacyAnswer.parse({ data_type: "x" }).purposes.push("mine");
    expect(PrivacyAnswer.parse({ data_type: "x" }).purposes).toEqual([]);
  });
});

describe("boolean fields take pydantic's lax booleans", () => {
  // Every boolean field of the three models, as [label, the field's value in a listing, the listing for a value]
  const RATING_FLAGS = GOLDEN.facts.age_rating_fields
    .filter(({ kind }) => kind === "boolean")
    .map(({ name }) => name);
  const FIELDS: { loc: (string | number)[]; listing: (value: unknown) => unknown }[] = [
    { loc: ["collects_data"], listing: (value) => ({ ...BASE, collects_data: value }) },
    ...RATING_FLAGS.map((name) => ({
      loc: ["age_rating", name],
      listing: (value: unknown) => ({ ...BASE, age_rating: { [name]: value } }),
    })),
    ...["linked_to_user", "used_for_tracking"].map((name) => ({
      loc: ["privacy", 0, name],
      listing: (value: unknown) => ({ ...BASE, privacy: [{ data_type: "x", [name]: value }] }),
    })),
  ];

  /** The value at a path of a parsed listing. */
  function at(value: unknown, path: readonly (string | number)[]): unknown {
    return path.reduce((node, key) => (node as Record<string | number, unknown>)[key], value);
  }

  it.each(GOLDEN.booleans)("$value", ({ value, result, error }) => {
    expect(FIELDS).toHaveLength(8);
    for (const { loc, listing } of FIELDS) {
      const data = listing(value);
      if (error === undefined) {
        expect(at(StoreListing.parse(data), loc), loc.join(".")).toBe(result);
      } else {
        expect(problemsOf(StoreListing, data)).toEqual([{ loc, msg: error.msg }]);
      }
    }
  });

  it("knows the words in any mix of cases", () => {
    // measured with pydantic
    for (const [word, result] of [
      ["yEs", true],
      ["TrUe", true],
      ["oN", true],
      ["oFF", false],
    ] as const) {
      expect(StoreListing.parse({ ...BASE, collects_data: word }).collects_data, word).toBe(result);
    }
  });

  it("leaves the caller's data as it is", () => {
    const data = { ...BASE, collects_data: "yes", age_rating: { gambling: 1 } };
    const before = structuredClone(data);
    StoreListing.parse(data);
    expect(data).toEqual(before);
  });
});

describe("drafts know no URLs", () => {
  it("drops the URL a writer made up", () => {
    // test_after_the_approval_forge_drafts_the_listing_and_has_it_reviewed: URLs are the user's
    const draft = ListingDraft.parse({ ...DRAFT, support_url: "https://made-up.example/support" });
    expect(draft).not.toHaveProperty("support_url");
    const listing = StoreListing.parse(draft);
    expect(listing.name).toBe("Tally");
    expect(listing.support_url).toBe("");
  });

  it.each(GOLDEN.drafts)("$name", ({ input, draft_json, store_json, errors }) => {
    if (errors !== undefined) {
      expect(problemsOf(ListingDraft, input)).toEqual(withoutType(errors));
      return;
    }
    const draft = ListingDraft.parse(input);
    expect(JSON.stringify(draft, null, 2)).toBe(draft_json);
    expect(JSON.stringify(StoreListing.parse(draft), null, 2)).toBe(store_json);
  });
});

describe("the approval's answers", () => {
  // The web server recognises the question by its options in exactly this order (apple/questions.py and
  // hosting/questions.py in Forge Web).
  it("has the texts of apple_flow.py and app_flow.py", () => {
    expect(APPROVE).toBe("Ready for Apple");
    expect(GO_LIVE).toBe("Ready to go live");
    expect(SEND_BACK).toBe("Send it back to the agent");
    expect(NOT_YET).toBe("Not yet");
  });

  it("offers them in Python's order", () => {
    expect(APPLE_OPTIONS).toEqual(["Not yet", "Ready for Apple", "Send it back to the agent"]);
    expect(GO_LIVE_OPTIONS).toEqual(["Not yet", "Ready to go live", "Send it back to the agent"]);
  });
});

describe("where the files go", () => {
  it("names the folders and the listing with forward slashes on every platform", () => {
    expect(SCREENS_DIR).toBe(".forge/out/apple");
    expect(OUT_DIR).toBe(".forge/out/app");
    expect(LISTING).toBe(".forge/out/apple/listing.json");
  });

  it("names a screenshot by its platform and mode", () => {
    const platforms: ApplePlatform[] = ["ios", "ipados", "macos", "watchos"];
    expect(platforms.flatMap((name) => [screenFileName(name, false), screenFileName(name, true)])).toEqual([
      "ios-light.png",
      "ios-dark.png",
      "ipados-light.png",
      "ipados-dark.png",
      "macos-light.png",
      "macos-dark.png",
      "watchos-light.png",
      "watchos-dark.png",
    ]);
  });

  it.each([
    ["../../../evil"],
    ["ios/../../evil"],
    ["..\\evil"],
    ["/etc/ios"],
    ["C:ios"],
    ["ios\0"],
    ["ios\n"],
    ["iOS"],
    ["tvos"],
    ["toString"],
    [""],
    [["ios"]],
    [null],
    [undefined],
  ])("refuses %j as a platform (a Mac's answer is foreign input)", (platform) => {
    expect(() => screenFileName(platform as ApplePlatform, false)).toThrow();
  });
});
