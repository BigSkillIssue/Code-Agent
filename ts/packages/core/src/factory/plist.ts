// Apple property lists as XML, for the privacy manifest and the entitlements (Python: plistlib.dumps).
import { compareCodePoints } from "../models/pystr.js";

/** What a property list's dictionary can hold here (plistlib knows more, nothing needs it). */
export type PlistValue = boolean | string | readonly string[];

const HEAD = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`;

/** A dictionary as an XML property list, its keys sorted, as Python's `plistlib.dumps`. */
export function plistXml(dict: Readonly<Record<string, PlistValue>>): string {
  const entries = Object.entries(dict).sort(([a], [b]) => compareCodePoints(a, b));
  const body = entries.map(([key, value]) => `\t<key>${escapeXml(key)}</key>\n${element(value)}`).join("");
  return `${HEAD}${body}</dict>\n</plist>\n`;
}

/** A value of the dictionary as indented XML lines. */
function element(value: PlistValue): string {
  if (typeof value === "boolean") {
    return `\t<${value}/>\n`;
  }
  if (typeof value === "string") {
    return `\t<string>${escapeXml(value)}</string>\n`;
  }
  if (value.length === 0) {
    return "\t<array/>\n";
  }
  const items = value.map((item) => `\t\t<string>${escapeXml(item)}</string>\n`).join("");
  return `\t<array>\n${items}\t</array>\n`;
}

/** The text with &, < and > escaped; quotes stay as they are, as in plistlib. */
function escapeXml(text: string): string {
  return text.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
}
