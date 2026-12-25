// zod's schema issues as the app manifest's problems: Python's dotted field path (pydantic's `loc`), one problem
// per unknown key, and pydantic's wording for the errors a manifest commonly has, so reports read alike.
import type { z } from "zod";
import { choiceText, modelText, patternText, tooFewText, tooManyText, typeText } from "./pydantic-text.js";

/** One thing wrong in a manifest, named by its dotted field (its shape is the ManifestProblem model). */
export interface Problem {
  field: string;
  message: string;
  line: number | null;
}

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
      return value === undefined ? "Field required" : wrongType(issue, value);
    case "invalid_value":
      return choiceText(issue.values);
    case "invalid_format":
      return issue.format === "regex" && issue.pattern !== undefined
        ? patternText(patternOf(issue.pattern))
        : issue.message;
    case "too_small":
      return Array.isArray(value)
        ? tooFewText(issue.minimum, value.length)
        : `Input should be greater than or equal to ${issue.minimum}`;
    case "too_big":
      return Array.isArray(value)
        ? tooManyText(issue.maximum, value.length)
        : `Input should be less than or equal to ${issue.maximum}`;
    default:
      return issue.message;
  }
}

/** pydantic's text for a value of the wrong type; where a table belongs, it names the table's model. */
function wrongType(issue: z.core.$ZodIssueInvalidType, value: unknown): string {
  const keys = issue.path.map(String).filter((key) => !/^\d+$/.test(key));
  const model = issue.expected === "object" ? MODELS[keys.at(-1) ?? ""] : undefined;
  return model === undefined ? (typeText(issue.expected, value) ?? issue.message) : modelText(model);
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

/** A pattern as written in the model: zod gives the regex's source, in which "/" is escaped. */
function patternOf(source: string): string {
  const literalForm = /^\/(.*)\/[a-z]*$/s.exec(source);
  return (literalForm?.[1] ?? source).replaceAll("\\/", "/");
}
