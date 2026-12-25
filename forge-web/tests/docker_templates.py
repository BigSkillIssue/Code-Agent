"""Docker's `-f`/`--format` templates for the stand-in Docker: the part of Go's text/template
the host worker may use. Fields (`.IPAM.Config`), `index`, `json`, `join`, methods with arguments
(`.Label "forge.app"`), brackets, `|`, `range` and `if` with `else`, and `{{-`/`-}}`."""

import json
import re
from collections.abc import Callable, Mapping
from typing import Any

ACTION = re.compile(r"\{\{(-\s)?(.*?)(\s-)?\}\}", re.DOTALL)
TOKEN = re.compile(r'\s*("(?:[^"\\]|\\.)*"|`[^`]*`|-?\d+|[()|]|\.?[A-Za-z_][\w.]*|\.)')


class StringMap(dict[str, str]):
    """A map of texts (labels): in Go a missing key is the empty text, not nothing."""


class TemplateError(Exception):
    """The template does not parse (`code` 64) or does not fit the data (`code` 1)."""

    def __init__(self, message: str, code: int = 1) -> None:
        super().__init__(f"template parsing error: {message}")
        self.code = code


def index_of(thing: Any, *keys: Any) -> Any:
    """Go's `index`: a map's missing key is nothing, a list's missing entry an error."""
    for key in keys:
        if isinstance(thing, list):
            if not isinstance(key, int) or not 0 <= key < len(thing):
                raise TemplateError(f"error calling index: index out of range: {key}")
            thing = thing[key]
        elif isinstance(thing, Mapping):
            thing = thing.get(key, "" if isinstance(thing, StringMap) else None)
        else:
            raise TemplateError("error calling index: index of untyped nil")
    return thing


FUNCTIONS: dict[str, Callable[..., Any]] = {
    "json": lambda value: json.dumps(value, separators=(",", ":")),
    "join": lambda items, by: by.join(items),
    "index": index_of,
    "len": len,
}


def field(thing: Any, path: str) -> Any:
    """`.A.B` of a thing; a field that is not there is an error, as for Docker's own types."""
    for name in (part for part in path.split(".") if part):
        if not isinstance(thing, Mapping):
            raise TemplateError(f"nil pointer evaluating {name}")
        if name not in thing:
            raise TemplateError(f"can't evaluate field {name}")
        thing = thing[name]
    return thing


def shown(value: Any) -> str:
    """A value as Go prints it."""
    if value is None:
        return "<no value>"
    if isinstance(value, bool):
        return str(value).lower()
    if isinstance(value, Mapping):
        return "map[" + " ".join(f"{k}:{shown(v)}" for k, v in sorted(value.items())) + "]"
    if isinstance(value, list):
        return "[" + " ".join(shown(v) for v in value) + "]"
    return str(value)


class Expression:
    """One action's expression, evaluated against the current thing (`.`)."""

    def __init__(self, text: str, dot: Any) -> None:
        self.tokens: list[str] = []
        self.dot = dot
        at = 0
        while text[at:].strip():
            match = TOKEN.match(text, at)
            if match is None:
                raise TemplateError(f"unexpected {text[at:]!r}", 64)
            self.tokens.append(match[1])
            at = match.end()

    def value(self) -> Any:
        """The value of the whole expression."""
        found = self.pipeline()
        if self.tokens:
            raise TemplateError(f"unexpected {self.tokens[0]!r}", 64)
        return found

    def pipeline(self) -> Any:
        found = self.command([])
        while self.tokens and self.tokens[0] == "|":
            self.tokens.pop(0)
            found = self.command([found])
        return found

    def command(self, piped: list[Any]) -> Any:
        operands = []
        while self.tokens and self.tokens[0] not in ("|", ")"):
            operands.append(self.operand())
        if not operands:
            raise TemplateError("missing value for command", 64)
        first, *rest = operands
        if callable(first):
            return first(*rest, *piped)
        if rest or piped:
            raise TemplateError("can't give argument to non-function", 64)
        return first

    def operand(self) -> Any:
        token = self.tokens.pop(0)
        if token == "(":
            found = self.pipeline()
            if not self.tokens or self.tokens.pop(0) != ")":
                raise TemplateError("unclosed left paren", 64)
            if self.tokens and len(self.tokens[0]) > 1 and self.tokens[0].startswith("."):
                return field(found, self.tokens.pop(0))
            return found
        if token[0] in '"`':
            return json.loads(token) if token[0] == '"' else token[1:-1]
        if token.startswith("."):
            return field(self.dot, token)
        if token.lstrip("-").isdigit():
            return int(token)
        if token in FUNCTIONS:
            return FUNCTIONS[token]
        raise TemplateError(f'function "{token}" not defined', 64)


def render(template: str, thing: Any) -> str:
    """The template filled in for one thing."""
    parts: list[tuple[str, str]] = []  # ("text" | "action", ...)
    at, trim = 0, False
    for match in ACTION.finditer(template):
        text = template[at : match.start()]
        text = text.lstrip() if trim else text
        parts += [("text", text.rstrip() if match[1] else text), ("action", match[2].strip())]
        at, trim = match.end(), bool(match[3])
    parts.append(("text", template[at:].lstrip() if trim else template[at:]))
    if any(kind == "text" and "{{" in text for kind, text in parts):
        raise TemplateError("unclosed action", 64)
    out, stopped = block(parts, thing)
    if stopped or parts:
        raise TemplateError(f"unexpected {{{{{stopped}}}}}", 64)
    return out


def block(parts: list[tuple[str, str]], dot: Any) -> tuple[str, str]:
    """Render until `end`, `else` or the last part (taken from `parts`); what stopped it."""
    out = []
    while parts:
        kind, text = parts.pop(0)
        word, _, rest = text.partition(" ")
        if kind == "text":
            out.append(text)
        elif text in ("end", "else"):
            return "".join(out), text
        elif word in ("range", "if"):
            out.append(repeated(parts, Expression(rest, dot).value(), dot, word == "range"))
        else:
            out.append(shown(Expression(text, dot).value()))
    return "".join(out), ""


def repeated(parts: list[tuple[str, str]], found: Any, dot: Any, each: bool) -> str:
    """A `range` (its body for each entry) or an `if`, with its `else`."""
    dots = [dot] if not each else found.values() if isinstance(found, Mapping) else found or []
    body = parts[:]
    out = "".join(block(body[:], one)[0] for one in dots) if found else ""
    stopped = skip(parts)
    if stopped == "else":
        other, _ = block(parts[:], dot)
        out = out if found else other
        stopped = skip(parts)
    if stopped != "end":
        raise TemplateError("unexpected EOF", 64)
    return out


def skip(parts: list[tuple[str, str]]) -> str:
    """Drop the parts up to this level's `end` or `else`; which it was."""
    depth = 0
    while parts:
        kind, text = parts.pop(0)
        if kind != "action":
            continue
        if text.partition(" ")[0] in ("range", "if"):
            depth += 1
        elif text == "end" and depth:
            depth -= 1
        elif text in ("end", "else") and not depth:
            return text
    return ""
