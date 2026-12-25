// pydantic's lax mode for the app manifest's int and bool fields, applied to the parsed TOML before zod checks it:
// Python accepts `port = "3000"` or `digital_goods = "yes"`, so the TypeScript Forge must too. A value pydantic
// refuses is left as it is, so that zod refuses it and manifest-issues.ts words the refusal as pydantic does.

// pydantic's int from a string: ASCII digits with single underscores between them, an optional sign, and
// optionally a fraction of only zeros ("3.0" is 3); whitespace around it is ignored.
const INT_TEXT = /^[+-]?\d+(?:_\d+)*(?:\.0+)?$/;
const TRUE_TEXTS = ["1", "on", "t", "true", "y", "yes"];
const FALSE_TEXTS = ["0", "off", "f", "false", "n", "no"];

/** True for a TOML table (an object, not an array or a date). */
export function isTable(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value) && !(value instanceof Date);
}

/** Coerces the manifest's int and bool fields in place where pydantic's lax mode would. */
export function coerceLax(data: Record<string, unknown>): void {
  const { services, storage, mail, payments } = data;
  for (const service of Array.isArray(services) ? services : []) {
    coerce(service, "port", laxInt);
  }
  coerce(storage, "max_gb", laxInt);
  coerce(mail, "daily_limit", laxInt);
  coerce(payments, "digital_goods", laxBool);
}

/**
 * Replaces the dates that stand where a table belongs by texts, in place. zod takes a JavaScript Date for an object
 * and would fill in the table's defaults; a text it refuses, as pydantic refuses a Python date.
 */
export function datesAsTexts(data: Record<string, unknown>): void {
  for (const key of ["database", "storage", "mail", "payments"]) {
    coerce(data, key, dateText);
  }
  const { services } = data;
  if (Array.isArray(services)) {
    Object.assign(data, { services: services.map((service: unknown) => dateText(service) ?? service) });
  }
}

/** A date as a text; undefined for anything else. */
function dateText(value: unknown): string | undefined {
  return value instanceof Date ? String(value) : undefined;
}

/** Replaces one field of a table by its coerced value, if the table has the field and pydantic would coerce it. */
function coerce(
  table: unknown,
  key: string,
  convert: (value: unknown) => string | number | boolean | undefined,
): void {
  if (!isTable(table) || !Object.hasOwn(table, key)) {
    return;
  }
  const value = convert(table[key]);
  if (value !== undefined) {
    table[key] = value;
  }
}

/** pydantic's lax int: from a bool or from a string of an integer; anything else is left to zod. */
function laxInt(value: unknown): number | undefined {
  if (typeof value === "boolean") {
    return value ? 1 : 0;
  }
  if (typeof value !== "string") {
    return undefined; // TOML gives an integral float as a whole number already
  }
  const text = value.trim();
  return INT_TEXT.test(text) ? Number(text.replace(/_/g, "").replace(/\.0+$/, "")) : undefined;
}

/** pydantic's lax bool: from 0 or 1 and from the words it knows, in any case; anything else is left to zod. */
export function laxBool(value: unknown): boolean | undefined {
  if (value === 0 || value === 1) {
    return value === 1;
  }
  if (typeof value !== "string") {
    return undefined;
  }
  const text = value.toLowerCase();
  return TRUE_TEXTS.includes(text) ? true : FALSE_TEXTS.includes(text) ? false : undefined;
}
