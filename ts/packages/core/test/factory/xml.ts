// Test helper (no tests here): a small XML reader standing in for Python's xml.etree.ElementTree in the
// template tests (no XML package is allowed, AGENTS.md rule 9). It refuses what is not well-formed: unclosed or
// crossed tags, unquoted or repeated attributes, a bare `&`, text or a second element outside the root.

/** One element: its name, attributes, child elements and the text directly inside it. */
export interface XmlElement {
  readonly name: string;
  readonly attrs: Readonly<Record<string, string>>;
  readonly children: XmlElement[];
  text: string;
}

const NAME = "[A-Za-z_][\\w.:-]*";
const OPEN_TAG = new RegExp(`<(${NAME})((?:\\s+${NAME}\\s*=\\s*(?:"[^"<]*"|'[^'<]*'))*)\\s*(/?)>`, "y");
const CLOSE_TAG = new RegExp(`</(${NAME})\\s*>`, "y");
const ATTRIBUTE = new RegExp(`(${NAME})\\s*=\\s*(?:"([^"<]*)"|'([^'<]*)')`, "g");
const BAD_AMPERSAND = /&(?!(?:#x[0-9A-Fa-f]+|#[0-9]+|lt|gt|amp|quot|apos);)/;
const ENTITIES: Readonly<Record<string, string>> = { lt: "<", gt: ">", amp: "&", quot: '"', apos: "'" };

/** Character data with its entities replaced; a bare `&` is an error. */
function decode(raw: string): string {
  if (BAD_AMPERSAND.test(raw)) {
    throw new Error(`a bare & in ${JSON.stringify(raw.slice(0, 40))}`);
  }
  return raw.replace(/&(#x[0-9A-Fa-f]+|#[0-9]+|[a-z]+);/g, (_all, ref: string) => {
    if (ref.startsWith("#x")) {
      return String.fromCodePoint(Number.parseInt(ref.slice(2), 16));
    }
    if (ref.startsWith("#")) {
      return String.fromCodePoint(Number.parseInt(ref.slice(1), 10));
    }
    return ENTITIES[ref] ?? "";
  });
}

/** The attributes of an opening tag; a repeated one is an error. */
function attributes(raw: string): Record<string, string> {
  const found: Record<string, string> = {};
  for (const match of raw.matchAll(ATTRIBUTE)) {
    const name = match[1] ?? "";
    if (name in found) {
      throw new Error(`attribute ${name} given twice`);
    }
    found[name] = decode(match[2] ?? match[3] ?? "");
  }
  return found;
}

/** The index after a markup section that ends with `end`; an unfinished one is an error. */
function skipPast(text: string, from: number, end: string): number {
  const at = text.indexOf(end, from);
  if (at < 0) {
    throw new Error(`no ${end} after position ${from}`);
  }
  return at + end.length;
}

/** The root element of an XML document, like ElementTree.fromstring; throws when it is not well-formed. */
export function parseXml(text: string): XmlElement {
  const stack: XmlElement[] = [];
  let root: XmlElement | null = null;
  let i = 0;
  while (i < text.length) {
    const top = stack.at(-1);
    if (text.startsWith("<?", i)) {
      i = skipPast(text, i + 2, "?>");
    } else if (text.startsWith("<!--", i)) {
      i = skipPast(text, i + 4, "-->");
    } else if (text.startsWith("<![CDATA[", i)) {
      const end = skipPast(text, i + 9, "]]>");
      if (top === undefined) {
        throw new Error("CDATA outside the root element");
      }
      top.text += text.slice(i + 9, end - 3);
      i = end;
    } else if (text.startsWith("<!", i)) {
      i = skipPast(text, i + 2, ">");
    } else if (text.startsWith("</", i)) {
      CLOSE_TAG.lastIndex = i;
      const match = CLOSE_TAG.exec(text);
      if (match === null || top === undefined || match[1] !== top.name) {
        throw new Error(`a closing tag that closes nothing open at position ${i}`);
      }
      stack.pop();
      i = CLOSE_TAG.lastIndex;
    } else if (text[i] === "<") {
      OPEN_TAG.lastIndex = i;
      const match = OPEN_TAG.exec(text);
      if (match === null) {
        throw new Error(`a malformed tag at position ${i}: ${JSON.stringify(text.slice(i, i + 40))}`);
      }
      const element: XmlElement = {
        name: match[1] ?? "",
        attrs: attributes(match[2] ?? ""),
        children: [],
        text: "",
      };
      if (top !== undefined) {
        top.children.push(element);
      } else if (root !== null) {
        throw new Error("a second root element");
      } else {
        root = element;
      }
      if (match[3] !== "/") {
        stack.push(element);
      }
      i = OPEN_TAG.lastIndex;
    } else {
      const next = text.indexOf("<", i);
      const raw = text.slice(i, next < 0 ? text.length : next);
      if (top !== undefined) {
        top.text += decode(raw);
      } else if (raw.trim() !== "") {
        throw new Error(`text outside the root element: ${JSON.stringify(raw.slice(0, 40))}`);
      }
      i = next < 0 ? text.length : next;
    }
  }
  if (stack.length > 0 || root === null) {
    throw new Error(stack.length > 0 ? `<${stack.at(-1)?.name}> is never closed` : "no root element");
  }
  return root;
}

/** The element and every element below it with this name, in document order (ElementTree's iter). */
export function iterElements(element: XmlElement, name: string): XmlElement[] {
  const own = element.name === name ? [element] : [];
  return [...own, ...element.children.flatMap((child) => iterElements(child, name))];
}

/** The text of the first element at a child path such as `PropertyGroup/TargetFramework`, or null. */
export function findText(element: XmlElement, path: string): string | null {
  let level: XmlElement[] = [element];
  for (const step of path.split("/")) {
    level = level.flatMap((parent) => parent.children.filter((child) => child.name === step));
  }
  return level[0]?.text ?? null;
}
