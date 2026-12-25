// Why a store listing is refused, in pydantic's words and with its `loc`: Forge Web shows them to the user. The
// texts are made while zod checks (as `error` functions of the schemas), because some need the refused value
// ("not 41", "Field required"), which zod leaves out of the issues it returns.
import type { z } from "zod";

/** One thing wrong in a listing: where (pydantic's `loc`, empty for the whole input) and what. */
export interface ListingProblem {
  loc: (string | number)[];
  msg: string;
}

/** What zod tells an `error` function, with the refused value in `input`. */
type RawIssue = z.core.$ZodRawIssue;

const PROBLEMS_LIMIT = 2000; // characters, as Forge Web's problems_of cuts them

/** pydantic's message for a refused text, list, choice or boolean; undefined leaves the wording to zod. */
export function pydanticText(issue: RawIssue): string | undefined {
  if (issue.input === undefined) {
    return "Field required";
  }
  switch (issue.code) {
    case "invalid_type":
      return typeText(issue.expected, issue.input);
    case "invalid_value":
      return `Input should be ${choices(issue.values.map((value) => `'${String(value)}'`))}`;
    case "too_small":
      return `String should have at least ${characters(issue.minimum)}`;
    case "too_big":
      return Array.isArray(issue.input)
        ? `List should have at most ${issue.maximum} items after validation, not ${issue.input.length}`
        : `String should have at most ${characters(issue.maximum)}`;
    default:
      return undefined;
  }
}

/** pydantic's message for anything but an object where the model `name` is expected. */
export function modelText(name: string): string {
  return `Input should be a valid dictionary or instance of ${name}`;
}

/** pydantic's message for a text that does not match the pattern, which is given as Python writes it. */
export function patternText(pattern: string): string {
  return `String should match pattern '${pattern}'`;
}

/** The problems of a refused StoreListing or ListingDraft, in the order of the model's fields. */
export function listingProblems(error: z.ZodError): ListingProblem[] {
  const problems = error.issues.map((issue) => ({
    loc: issue.path.map((key) => (typeof key === "number" ? key : String(key))),
    msg: issue.message,
  }));
  // zod measures the length of a list given for a text (and the reverse) although its type is refused already;
  // pydantic stops at the first problem of a value.
  return problems.filter(({ loc }, index) => !sameLoc(loc, problems[index - 1]?.loc));
}

/** The problems as the one line Forge Web shows, cut at 2000 characters. */
export function problemsText(problems: readonly ListingProblem[]): string {
  return problems
    .map(({ loc, msg }) => `${loc.join(".") || "listing"}: ${msg}`)
    .join("; ")
    .slice(0, PROBLEMS_LIMIT);
}

/** True when two problems are about the same value. */
function sameLoc(loc: ListingProblem["loc"], other: ListingProblem["loc"] | undefined): boolean {
  return loc.length === other?.length && loc.every((key, index) => key === other[index]);
}

/** pydantic's text for a value of the wrong type. */
function typeText(expected: string, value: unknown): string | undefined {
  switch (expected) {
    case "string":
      return "Input should be a valid string";
    case "array":
      return "Input should be a valid list";
    case "boolean":
      // pydantic adds the detail for a text or a whole number, not for a fraction
      return typeof value === "string" || Number.isInteger(value)
        ? "Input should be a valid boolean, unable to interpret input"
        : "Input should be a valid boolean";
    default:
      return undefined;
  }
}

/** A number of characters, with pydantic's singular. */
function characters(count: number | bigint): string {
  return `${count} character${Number(count) === 1 ? "" : "s"}`;
}

/** pydantic's list of choices: 'a', 'b' or 'c'. */
function choices(items: readonly string[]): string {
  return `${items.slice(0, -1).join(", ")} or ${items.at(-1)}`;
}
