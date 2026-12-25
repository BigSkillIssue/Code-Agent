// Why a store listing is refused, in pydantic's words (card U41c, decision 4: Python's texts and `loc`). Forge Web
// shows them to the user. Runs the group `invalid` of contracts/golden/apple/listing.json. Its errors are those of
// `model_validate` on a parsed object; the other wording of `model_validate_json` (`errors_json_mode`: "Input should
// be an object") is not ported, because TypeScript always parses the JSON first. Cases marked "measured" are not in
// the golden data: their expected values come from pydantic 2.13.5 with the models of apple_listing.py.
import { describe, expect, it } from "vitest";
import { ListingDraft, problemsText, StoreListing } from "../../src/factory/store-listing.js";
import { BASE, GOLDEN, problemsOf, withoutType } from "./store-listing-data.js";

const URL_TEXT = "String should match pattern '^$|^https://\\S{1,1990}$'";

describe("refused listings", () => {
  it.each(GOLDEN.invalid)("$name", ({ input, errors, problems }) => {
    const found = problemsOf(StoreListing, input);
    expect(found).toEqual(withoutType(errors));
    expect(problemsText(found)).toBe(problems);
  });

  it("has the URL pattern of the golden facts in its message", () => {
    expect(URL_TEXT).toBe(`String should match pattern '${GOLDEN.facts.url_pattern}'`);
  });
});

describe("a list that is too long", () => {
  // measured: pydantic says only that, and nothing about the entries
  const answers = (count: number) => Array.from({ length: count }, () => ({ data_type: "x" }));
  const texts = (count: number) => Array.from({ length: count }, () => "n");

  it.each([
    ["privacy, the first entry bad", { privacy: [{ data_type: "" }, ...answers(40)] }, "privacy", 40, 41],
    ["privacy, the last entry bad", { privacy: [...answers(40), { data_type: "" }] }, "privacy", 40, 41],
    ["notes, the first entry bad", { notes: [1, ...texts(20)] }, "notes", 20, 21],
    ["notes, the last entry bad", { notes: [...texts(20), 1] }, "notes", 20, 21],
    ["notes, far too many", { notes: texts(45) }, "notes", 20, 45],
  ])("%s", (_label, change, field, most, count) => {
    expect(problemsOf(StoreListing, { ...BASE, ...change })).toEqual([
      { loc: [field], msg: `List should have at most ${most} items after validation, not ${count}` },
    ]);
  });

  it("inside an entry, with the entry's other problems kept", () => {
    const privacy = [{ data_type: "", purposes: [1, ...texts(10)] }];
    expect(problemsOf(StoreListing, { ...BASE, privacy, notes: [1] })).toEqual([
      { loc: ["privacy", 0, "data_type"], msg: "String should have at least 1 character" },
      {
        loc: ["privacy", 0, "purposes"],
        msg: "List should have at most 10 items after validation, not 11",
      },
      { loc: ["notes", 0], msg: "Input should be a valid string" },
    ]);
  });
});

describe("several problems", () => {
  it("names the entry of each and keeps their order (measured)", () => {
    const privacy = [{ data_type: "x" }, { data_type: "", linked_to_user: "no", used_for_tracking: 3 }, {}];
    expect(problemsText(problemsOf(StoreListing, { ...BASE, privacy }))).toBe(
      "privacy.1.data_type: String should have at least 1 character; " +
        "privacy.1.used_for_tracking: Input should be a valid boolean, unable to interpret input; " +
        "privacy.2.data_type: Field required",
    );
  });

  it("follows the order of the model's fields inside the age rating, not the input's (measured)", () => {
    const age_rating = { advertising: "x", violence_realistic: 1, contests: "none" };
    expect(problemsText(problemsOf(StoreListing, { ...BASE, age_rating }))).toBe(
      "age_rating.contests: Input should be 'NONE', 'INFREQUENT' or 'FREQUENT'; " +
        "age_rating.violence_realistic: Input should be 'NONE', 'INFREQUENT' or 'FREQUENT'; " +
        "age_rating.advertising: Input should be a valid boolean, unable to interpret input",
    );
  });

  it("reports the keywords' bytes next to other problems (measured)", () => {
    expect(problemsText(problemsOf(StoreListing, { ...BASE, name: "", keywords: "ä".repeat(51) }))).toBe(
      "name: String should have at least 2 characters; " +
        "keywords: Value error, the keywords may take at most 100 bytes",
    );
  });
});

describe("the one line for the user", () => {
  it("is cut at 2000 characters", () => {
    // problems_of in Forge Web's apple/listing.py; 40 refused entries make 2508 characters (measured)
    const privacy = Array.from({ length: 40 }, () => ({ data_type: "" }));
    const problems = problemsOf(StoreListing, { ...BASE, privacy });
    expect(problems).toHaveLength(40);
    const whole = privacy
      .map((_entry, index) => `privacy.${index}.data_type: String should have at least 1 character`)
      .join("; ");
    expect(whole).toHaveLength(2508);
    expect(problemsText(problems)).toBe(whole.slice(0, 2000));
  });

  it("is empty without problems", () => {
    expect(problemsText([])).toBe("");
  });
});

describe("a draft's problems", () => {
  it("name the draft's own model, and the nested one", () => {
    const wrong = "Input should be a valid dictionary or instance of";
    expect(problemsOf(ListingDraft, null)).toEqual([{ loc: [], msg: `${wrong} ListingDraft` }]);
    expect(problemsOf(StoreListing, null)).toEqual([{ loc: [], msg: `${wrong} StoreListing` }]);
    expect(problemsOf(ListingDraft, { ...BASE, age_rating: 5 })).toEqual([
      { loc: ["age_rating"], msg: `${wrong} AgeRating` },
    ]);
  });
});

describe("a value of the wrong type", () => {
  // Zod also runs the length check on a value that is no string or list at all; pydantic stops at the type.
  it("is reported once, without its length", () => {
    expect(problemsOf(StoreListing, { ...BASE, name: [] })).toEqual([
      { loc: ["name"], msg: "Input should be a valid string" },
    ]);
    expect(problemsOf(StoreListing, { ...BASE, notes: "x".repeat(21) })).toEqual([
      { loc: ["notes"], msg: "Input should be a valid list" },
    ]);
  });
});

describe("white space in a URL", () => {
  // Unicode's White_Space, which the Rust regex behind pydantic's \S uses (measured for U+0000 to U+30FF and
  // U+FE01 to U+FFFF): JavaScript's \s lacks U+0085 and has U+FEFF.
  const RANGES = [
    [0x09, 0x0d],
    [0x20, 0x20],
    [0x85, 0x85],
    [0xa0, 0xa0],
    [0x1680, 0x1680],
    [0x2000, 0x200a],
    [0x2028, 0x2029],
    [0x202f, 0x202f],
    [0x205f, 0x205f],
    [0x3000, 0x3000],
  ] as const;

  it("is refused in all three URLs, and every other character up to U+30FF is accepted", () => {
    const refused: number[] = [];
    for (let code = 0; code < 0x3100; code += 1) {
      const url = `https://a${String.fromCodePoint(code)}b`;
      if (!StoreListing.safeParse({ ...BASE, support_url: url }).success) {
        refused.push(code);
      }
    }
    const spaces = RANGES.flatMap(([first, last]) =>
      Array.from({ length: last - first + 1 }, (_item, index) => first + index),
    );
    expect(refused).toEqual(spaces);
    for (const field of ["support_url", "marketing_url", "privacy_policy_url"]) {
      const listing = { ...BASE, [field]: "https://a\u0085b" };
      expect(problemsOf(StoreListing, listing)).toEqual([{ loc: [field], msg: URL_TEXT }]);
      expect(StoreListing.safeParse({ ...BASE, [field]: "https://a\ufeffb" }).success, field).toBe(true);
    }
  });
});
