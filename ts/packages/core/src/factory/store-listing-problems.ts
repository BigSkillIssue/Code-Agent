// Why a store listing is refused, in pydantic's words and with its `loc`: Forge Web shows them to the user. The
// texts are made while zod checks (as `error` functions of the schemas), because some need the refused value
// ("not 41", "Field required"), which zod leaves out of the issues it returns.
import type { z } from "zod";
import { choiceText, oncePerValue, tooManyText, typeText } from "./pydantic-text.js";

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
      return choiceText(issue.values);
    case "too_small":
      return `String should have at least ${characters(issue.minimum)}`;
    case "too_big":
      return Array.isArray(issue.input)
        ? tooManyText(issue.maximum, issue.input.length)
        : `String should have at most ${characters(issue.maximum)}`;
    default:
      return undefined;
  }
}

/** The problems of a refused StoreListing or ListingDraft, in the order of the model's fields. */
export function listingProblems(error: z.ZodError): ListingProblem[] {
  return oncePerValue(error.issues).map((issue) => ({
    loc: issue.path.map((key) => (typeof key === "number" ? key : String(key))),
    msg: issue.message,
  }));
}

/** The problems as the one line Forge Web shows, cut at 2000 characters. */
export function problemsText(problems: readonly ListingProblem[]): string {
  return problems
    .map(({ loc, msg }) => `${loc.join(".") || "listing"}: ${msg}`)
    .join("; ")
    .slice(0, PROBLEMS_LIMIT);
}

/** A number of characters, with pydantic's singular. */
function characters(count: number | bigint): string {
  return `${count} character${Number(count) === 1 ? "" : "s"}`;
}
