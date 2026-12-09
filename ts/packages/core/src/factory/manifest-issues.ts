// zod's schema issues as the app manifest's problems: Python's dotted field path (pydantic's `loc`), one problem
// per unknown key, and pydantic's wording for the errors a manifest commonly has, so reports read alike.
import type { z } from "zod";

/** One thing wrong in a manifest, named by its dotted field (its shape is the ManifestProblem model). */
export interface Problem {
  field: string;
  message: string;
  line: number | null;
}

/** pydantic's text for a value of the wrong type, by zod's expected type. */
const TYPE_TEXT: Readonly<Record<string, string>> = {
  string: "Input should be a valid string",
  int: "Input should be a valid integer",
  number: "Input should be a valid integer",
  boolean: "Input should be a valid boolean",
  array: "Input should be a valid list",
  object: "Input should be a valid dictionary",
  record: "Input should be a valid dictionary",
};
/** The model of a table, by the key it sits under, for pydantic's "or instance of <Model>". */
const MODELS: Readonly<Record<string, string>> = {
  services: "Service",
  database: "Database",
  storage: "Storage",
  mail: "Mail",
  payments: "Payments",
};

/** The problems of one zod issue on the parsed TOML `data`. */
export function issueProblems(issue: z.core.$ZodIssue, data: unknown): Problem[] {
  const at = issue.path.map(String);
  if (issue.code === "unrecognized_keys") {
    return issue.keys.map((key) => problem([...at, key].join("."), "unknown key"));
  }
  return [problem(at.join("."), messageOf(issue, valueAt(data, issue.path)))];
}

/** A problem without a line (only TOML syntax errors have one). */
export function problem(field: string, message: string): Problem {
  return { field, message, line: null };
}

/** pydantic's message for an issue where it has one, else zod's own. */
function messageOf(issue: z.core.$ZodIssue, value: unknown): string {
  switch (issue.code) {
    case "invalid_type":
      return value === undefined ? "Field required" : typeText(issue, value);
    case "invalid_value":
      return `Input should be ${choices(issue.values.map(literal))}`;
    case "invalid_format":
      return issue.format === "regex" && issue.pattern !== undefined
        ? `String should match pattern '${patternOf(issue.pattern)}'`
        : issue.message;
    case "too_small":
      return issue.origin === "array"
        ? `List should have at least ${issue.minimum} item${issue.minimum === 1 ? "" : "s"} after validation, not ${lengthOf(value)}`
        : `Input should be greater than or equal to ${issue.minimum}`;
    case "too_big":
      return issue.origin === "array"
        ? `List should have at most ${issue.maximum} items after validation, not ${lengthOf(value)}`
        : `Input should be less than or equal to ${issue.maximum}`;
    default:
      return issue.message;
  }
}

/** pydantic's text for a value of the wrong type, with the detail it adds for some inputs. */
function typeText(issue: z.core.$ZodIssueInvalidType, value: unknown): string {
  const text = TYPE_TEXT[issue.expected] ?? issue.message;
  if (issue.expected === "int" || issue.expected === "number") {
    if (typeof value === "string") {
      return `${text}, unable to parse string as an integer`;
    }
    return typeof value === "number" && !Number.isInteger(value)
      ? `${text}, got a number with a fractional part`
      : text;
  }
  // pydantic adds the detail for a text or a whole number, not for a fraction
  if (issue.expected === "boolean" && (typeof value === "string" || Number.isInteger(value))) {
    return `${text}, unable to interpret input`;
  }
  const keys = issue.path.map(String).filter((key) => !/^\d+$/.test(key));
  const model = issue.expected === "object" ? MODELS[keys.at(-1) ?? ""] : undefined;
  return model === undefined ? text : `${text} or instance of ${model}`;
}

/** The value at a path in the parsed data, or undefined where there is none. */
function valueAt(data: unknown, path: readonly PropertyKey[]): unknown {
  let value = data;
  for (const key of path) {
    if (typeof value !== "object" || value === null || typeof key === "symbol") {
      return undefined;
    }
    value = (value as Record<string | number, unknown>)[key];
  }
  return value;
}

/** The length of a list, as pydantic names it in its message. */
function lengthOf(value: unknown): number {
  return Array.isArray(value) ? value.length : 0;
}

/** A literal as Python's repr writes it in pydantic's message: 'text', 1, True. */
function literal(value: unknown): string {
  if (typeof value === "string") {
    return `'${value}'`;
  }
  if (typeof value === "boolean") {
    return value ? "True" : "False";
  }
  return String(value);
}

/** pydantic's list of choices: 'a', 'b' or 'c'. */
function choices(items: readonly string[]): string {
  return items.length < 2 ? (items[0] ?? "") : `${items.slice(0, -1).join(", ")} or ${items.at(-1)}`;
}

/** A pattern as written in the model: zod gives the regex's source, in which "/" is escaped. */
function patternOf(source: string): string {
  const literalForm = /^\/(.*)\/[a-z]*$/s.exec(source);
  return (literalForm?.[1] ?? source).replaceAll("\\/", "/");
}
