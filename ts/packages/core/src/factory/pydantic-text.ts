// pydantic's words for a refused value, used by the app manifest (manifest-issues.ts) and the App Store listing
// (store-listing-problems.ts): the Python and the TypeScript Forge report the same mistake with the same text.
import type { z } from "zod";

const DICTIONARY = "Input should be a valid dictionary";
/** pydantic's text for a value of the wrong type, by zod's expected type. */
const TYPE_TEXT: Readonly<Record<string, string>> = {
  string: "Input should be a valid string",
  int: "Input should be a valid integer",
  number: "Input should be a valid integer",
  boolean: "Input should be a valid boolean",
  array: "Input should be a valid list",
  object: DICTIONARY,
  record: DICTIONARY,
};

/** pydantic's text for a value of the wrong type, with the detail it adds for some values; undefined if unknown. */
export function typeText(expected: string, value: unknown): string | undefined {
  const text = TYPE_TEXT[expected];
  if (expected === "int" || expected === "number") {
    if (typeof value === "string") {
      return `${text}, unable to parse string as an integer`;
    }
    return typeof value === "number" && !Number.isInteger(value)
      ? `${text}, got a number with a fractional part`
      : text;
  }
  // The detail is for a text or a whole number, not for a fraction.
  if (expected === "boolean" && (typeof value === "string" || Number.isInteger(value))) {
    return `${text}, unable to interpret input`;
  }
  return text;
}

/** pydantic's text for anything but an object where the model `name` is expected. */
export function modelText(name: string): string {
  return `${DICTIONARY} or instance of ${name}`;
}

/** pydantic's text for a text that does not match the pattern, which is given as Python writes it. */
export function patternText(pattern: string): string {
  return `String should match pattern '${pattern}'`;
}

/** pydantic's text for a value that is none of the allowed ones: 'a', 'b' or 'c'. */
export function choiceText(allowed: readonly unknown[]): string {
  const shown = allowed.map(literal);
  const last = shown.at(-1) ?? "";
  return `Input should be ${shown.length < 2 ? last : `${shown.slice(0, -1).join(", ")} or ${last}`}`;
}

/** pydantic's text for a list with too few items. */
export function tooFewText(minimum: number | bigint, length: number): string {
  const items = Number(minimum) === 1 ? "item" : "items";
  return `List should have at least ${minimum} ${items} after validation, not ${length}`;
}

/** pydantic's text for a list with too many items. */
export function tooManyText(maximum: number | bigint, length: number): string {
  return `List should have at most ${maximum} items after validation, not ${length}`;
}

/**
 * zod's issues without a second one about the same value. zod measures the length of whatever has one, also when
 * its type is refused already; pydantic stops at the first problem of a value.
 */
export function oncePerValue(issues: readonly z.core.$ZodIssue[]): z.core.$ZodIssue[] {
  return issues.filter((issue, index) => !samePath(issue.path, issues[index - 1]?.path));
}

/** True when two paths lead to the same value. */
function samePath(path: readonly PropertyKey[], other: readonly PropertyKey[] | undefined): boolean {
  return path.length === other?.length && path.every((key, index) => key === other[index]);
}

/** A literal as Python's repr writes it in pydantic's text: 'text', 1, True. */
function literal(value: unknown): string {
  if (typeof value === "string") {
    return `'${value}'`;
  }
  if (typeof value === "boolean") {
    return value ? "True" : "False";
  }
  return String(value);
}
