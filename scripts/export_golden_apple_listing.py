"""Golden data of the store listing (U41c): what `StoreListing` accepts, refuses and writes.

Valid inputs carry the exact text of `model_dump_json(indent=2)` (what `save_listing` writes, with
no trailing newline) and of the compact `model_dump_json()` (what Forge Web keeps in its database).
Invalid inputs carry `errors()` as (loc, msg, type) in the order pydantic reports them.
"""

import json
from typing import Any, get_args

from export_golden_common import dump
from pydantic import BaseModel, ValidationError

from forge.apple_listing import URL, AgeRating, Category, Frequency, ListingDraft, StoreListing

BASE: dict[str, Any] = {
    "name": "Tally", "description": "Count things.", "primary_category": "PRODUCTIVITY"
}  # fmt: skip
FULL: dict[str, Any] = BASE | {
    "locale": "de-DE", "subtitle": "Zählen leicht gemacht", "keywords": "count,tally,zählen",
    "promotional_text": "New: dark mode.", "whats_new": "Fixes.", "copyright": "2026 Tally Ltd",
    "secondary_category": "UTILITIES",
    "age_rating": {"contests": "INFREQUENT", "violence_realistic": "FREQUENT", "gambling": True,
                   "advertising": True},
    "collects_data": True,
    "privacy": [{"data_type": "Crash Data", "purposes": ["App Functionality", "Analytics"],
                 "linked_to_user": False, "used_for_tracking": False},
                {"data_type": "Email Address", "linked_to_user": True}],
    "notes": ["check the privacy answers", "add the support page"],
    "support_url": "https://example.com/help", "marketing_url": "https://example.com",
    "privacy_policy_url": "https://example.com/privacy",
}  # fmt: skip
GONE = object()  # in `with_`: remove the field


def with_(base: dict[str, Any], **changes: Any) -> dict[str, Any]:
    """A copy of `base` with fields set; `GONE` removes one."""
    out = dict(base)
    for key, value in changes.items():
        if value is GONE:
            out.pop(key, None)
        else:
            out[key] = value
    return out


def errors_of(call: Any) -> list[dict[str, Any]] | None:
    """`errors()` of a failed validation as (loc, msg, type), or None when it was accepted."""
    try:
        call()
    except ValidationError as exc:
        return [{"loc": list(e["loc"]), "msg": e["msg"], "type": e["type"]} for e in exc.errors()]
    return None


def problem_lines(errors: list[dict[str, Any]]) -> str:
    """How Forge Web shows them: `loc.join('.') or 'listing'`, then the text, joined by `; `."""
    shown = (f"{'.'.join(str(p) for p in e['loc']) or 'listing'}: {e['msg']}" for e in errors)
    return "; ".join(shown)[:2000]


def validate(model: type[BaseModel], data: Any) -> tuple[Any, list[dict[str, Any]] | None]:
    """The model and no errors, or None and the errors; checks that JSON mode agrees."""
    errors = errors_of(lambda: model.model_validate(data))
    if errors is None:
        made = model.model_validate(data)
        again = model.model_validate_json(json.dumps(data))
        if made.model_dump_json() != again.model_dump_json():
            raise AssertionError(f"python and JSON mode disagree on {data!r}")
        return made, None
    return None, errors


def valid(name: str, data: Any, *, compact: bool = True) -> dict[str, Any]:
    """A case that is accepted: the saved text, and the compact text."""
    listing, errors = validate(StoreListing, data)
    if errors is not None:
        raise AssertionError(f"{name} should be valid: {errors}")
    entry: dict[str, Any] = {"name": name, "input": data,
                             "listing_json": listing.model_dump_json(indent=2)}  # fmt: skip
    if compact:
        entry["compact_json"] = listing.model_dump_json()
    return entry


def invalid(name: str, data: Any, note: str = "") -> dict[str, Any]:
    """A case that is refused: the errors, and the same errors in JSON mode if they differ."""
    _, errors = validate(StoreListing, data)
    if errors is None:
        raise AssertionError(f"{name} should be invalid")
    entry: dict[str, Any] = {"name": name, "input": data, "errors": errors,
                             "problems": problem_lines(errors)}  # fmt: skip
    in_json = errors_of(lambda: StoreListing.model_validate_json(json.dumps(data)))
    if in_json != errors:
        entry["errors_json_mode"] = in_json
    if note:
        entry["note"] = note
    return entry


def valid_cases() -> list[dict[str, Any]]:
    """Accepted listings: minimal, full, defaults, extras, and the limits themselves."""
    big = 4000
    cases = [
        valid("the three required fields", BASE),
        valid("every field", FULL),
        valid(
            "extra fields are dropped",
            with_(
                FULL,
                foo=1,
                age_rating={"gambling": 1, "x": 2},
                privacy=[{"data_type": "Crash Data", "x": 1}],
            ),
        ),
        valid("a null secondary category", with_(BASE, secondary_category=None)),
        valid(
            "every category is accepted",
            with_(BASE, primary_category="WEATHER", secondary_category="BOOKS"),
        ),
        valid(
            "the lowest limits",
            {"name": "ab", "description": "d", "primary_category": "GAMES", "locale": "en"},
        ),
        valid(
            "the highest limits",
            with_(
                BASE,
                name="n" * 30,
                subtitle="s" * 30,
                promotional_text="p" * 170,
                copyright="c" * 200,
                privacy=[{"data_type": "d" * 100, "purposes": ["x"] * 10}] * 40,
                notes=["n"] * 20,
            ),
        ),
        valid(
            "a description of 4000 characters", with_(BASE, description="d" * big), compact=False
        ),
        valid("what's new of 4000 characters", with_(BASE, whats_new="w" * big), compact=False),
        valid("emoji count one each: 30 in the name", with_(BASE, name="\U0001f600" * 30)),
        valid("a name of 2 emoji", with_(BASE, name="\U0001f600\U0001f600")),
        valid("a combining accent is two characters", with_(BASE, name="e\u0301" * 15)),
        valid("a name of 30 characters, 120 bytes", with_(BASE, name="\u20ac" * 30)),
        valid(
            "controls and separators are written as JSON escapes or raw",
            with_(
                BASE, description='a\x00b\x1fc\x7fd\x85e\u2028f\u2029g\ufeffh\U0010ffffi"\\/\t\n\r'
            ),
        ),
        valid(
            "non-ASCII is written raw", with_(FULL, name="Zählen \U0001f600", notes=["größer ✓"])
        ),
        valid("a keyword text of 100 bytes", with_(BASE, keywords="a" * 100)),
        valid("100 bytes of two-byte letters", with_(BASE, keywords="\u00e4" * 50)),
        valid("100 bytes of four-byte emoji", with_(BASE, keywords="\U0001f600" * 25)),
        valid("100 bytes of three-byte signs", with_(BASE, keywords="\u20ac" * 33 + "a")),
        valid("empty keywords", with_(BASE, keywords="")),
        valid(
            "the maximum URL: 1990 astral characters",
            with_(BASE, support_url="https://" + "\U0001f600" * 1990),
            compact=False,
        ),
        valid(
            "the maximum URL: 1990 ASCII characters",
            with_(BASE, marketing_url="https://" + "a" * 1990),
            compact=False,
        ),
        valid("an empty URL is fine", with_(BASE, support_url="", marketing_url="")),
    ]
    cases += [
        valid(f"a URL with {label}", with_(BASE, support_url=f"https://a{char}b"))
        for label, char in URL_OK
    ]
    cases += [valid(f"locale {loc}", with_(BASE, locale=loc)) for loc in LOCALES_OK]
    return cases


URL_OK = [  # (label, char between a and b) that the pattern allows
    ("U+FEFF inside (not white space)", "\ufeff"),
    ("U+180E inside", "\u180e"),
    ("U+200B inside", "\u200b"),
    ("U+001C inside (a Python line break)", "\x1c"),
    ("U+001F inside", "\x1f"),
    ("a path", "/x/y?z=1&w=2#f"),
    ("an astral character", "\U0001f600"),
]
URL_BAD = [  # (label, whole URL)
    ("http", "http://example.com"), ("no scheme", "example.com"), ("only the scheme", "https://"),
    ("capital scheme", "HTTPS://example.com"), ("leading space", " https://example.com"),
    ("trailing space", "https://example.com "), ("trailing newline", "https://example.com\n"),
    ("a space inside", "https://exa mple.com"), ("a tab inside", "https://a\tb"),
    ("a newline inside", "https://a\nb"), ("U+0085 inside", "https://a\u0085b"),
    ("U+00A0 inside", "https://a\u00a0b"), ("U+2028 inside", "https://a\u2028b"),
    ("U+3000 inside", "https://a\u3000b"), ("U+1680 inside", "https://a\u1680b"),
    ("U+2003 inside", "https://a\u2003b"), ("U+000B inside", "https://a\x0bb"),
    ("U+000C inside", "https://a\x0cb"),
    ("1991 astral characters", "https://" + "\U0001f600" * 1991),
    ("1991 ASCII characters", "https://" + "a" * 1991), ("a mailto link", "mailto:a@b.c"),
    ("full-width scheme", "https\uff1a//example.com"), ("only a space", " "),
]  # fmt: skip
LOCALES_OK = ["en", "en-US", "eng", "eng-Latn", "zh-Hans", "pt-BR", "de-de", "fr-CA", "sv-SE"]
LOCALES_BAD = ["english", "e", "EN", "En", "en_US", "en-U", "en-USAAA", "en-", "-US", "",
               "ｅｎ", "en\n", " en", "en ", "en-US-x", "e1", "en-12", "ää"]  # fmt: skip


def invalid_cases() -> list[dict[str, Any]]:
    """Refused listings, one problem each, then several at once."""
    cases = [
        invalid("name of 1 character", with_(BASE, name="T")),
        invalid("name of 31 characters", with_(BASE, name="x" * 31)),
        invalid("name of 31 emoji", with_(BASE, name="\U0001f600" * 31)),
        invalid("name of 1 emoji", with_(BASE, name="\U0001f600")),
        invalid(
            "name of 1 character with a combining accent counts 2: too long",
            with_(BASE, name="e\u0301" * 16),
        ),
        invalid("an empty name", with_(BASE, name="")),
        invalid("subtitle of 31 characters", with_(BASE, subtitle="y" * 31)),
        invalid("promotional text of 171 characters", with_(BASE, promotional_text="z" * 171)),
        invalid("an empty description", with_(BASE, description="")),
        invalid("a description of 4001 characters", with_(BASE, description="d" * 4001)),
        invalid("what's new of 4001 characters", with_(BASE, whats_new="w" * 4001)),
        invalid("a copyright of 201 characters", with_(BASE, copyright="c" * 201)),
        invalid("keywords of 102 bytes (51 two-byte letters)", with_(BASE, keywords="ä" * 51)),
        invalid("keywords of 101 bytes", with_(BASE, keywords="a" * 101)),
        invalid("keywords of 104 bytes (26 emoji)", with_(BASE, keywords="\U0001f600" * 26)),
        invalid(
            "keywords of 101 bytes (3 + 2 + 96)", with_(BASE, keywords="\u20ac\u00e4" + "a" * 96)
        ),
        invalid("a category that does not exist", with_(BASE, primary_category="TOYS")),
        invalid("a lower-case category", with_(BASE, primary_category="books")),
        invalid("a secondary category that does not exist", with_(BASE, secondary_category="TOYS")),
        invalid("a category of the wrong type", with_(BASE, primary_category=1)),
        invalid("a null primary category", with_(BASE, primary_category=None)),
        invalid("a frequency in lower case", with_(BASE, age_rating={"contests": "none"})),
        invalid("a frequency that is a number", with_(BASE, age_rating={"contests": 0})),
        invalid("a null frequency", with_(BASE, age_rating={"gambling_simulated": None})),
        invalid("a boolean that is a word", with_(BASE, age_rating={"gambling": "maybe"})),
        invalid("a boolean that is 2", with_(BASE, age_rating={"gambling": 2})),
        invalid("an age rating that is text", with_(BASE, age_rating="x")),
        invalid("an age rating that is a list", with_(BASE, age_rating=[])),
        invalid("a null age rating", with_(BASE, age_rating=None)),
        invalid("a privacy answer without a data type", with_(BASE, privacy=[{"data_type": ""}])),
        invalid(
            "a privacy data type of 101 characters", with_(BASE, privacy=[{"data_type": "d" * 101}])
        ),
        invalid(
            "a privacy answer with 11 purposes",
            with_(BASE, privacy=[{"data_type": "x", "purposes": ["p"] * 11}]),
        ),
        invalid(
            "a purpose that is a number", with_(BASE, privacy=[{"data_type": "x", "purposes": [1]}])
        ),
        invalid(
            "a purposes that is text", with_(BASE, privacy=[{"data_type": "x", "purposes": "p"}])
        ),
        invalid("41 privacy answers", with_(BASE, privacy=[{"data_type": "x"}] * 41)),
        invalid("21 notes", with_(BASE, notes=["n"] * 21)),
        invalid("privacy that is text", with_(BASE, privacy="x")),
        invalid("notes that is text", with_(BASE, notes="x")),
        invalid("a privacy entry that is text", with_(BASE, privacy=["x"])),
        invalid("a note that is a number", with_(BASE, notes=[1])),
        invalid(
            "a privacy answer with a bad flag",
            with_(BASE, privacy=[{"data_type": "x", "linked_to_user": "perhaps"}]),
        ),
        invalid("a name that is a number", with_(BASE, name=5)),
        invalid("a name that is a boolean", with_(BASE, name=True)),
        invalid("a null name", with_(BASE, name=None)),
        invalid("a null subtitle", with_(BASE, subtitle=None)),
        invalid("a null locale", with_(BASE, locale=None)),
        invalid("keywords that are a number", with_(BASE, keywords=5)),
        invalid("a null keywords", with_(BASE, keywords=None)),
        invalid("a description that is a list", with_(BASE, description=["x"])),
        invalid("a collects_data that is text", with_(BASE, collects_data="x")),
        invalid("a null collects_data", with_(BASE, collects_data=None)),
        invalid("name missing", with_(BASE, name=GONE)),
        invalid("description missing", with_(BASE, description=GONE)),
        invalid("primary category missing", with_(BASE, primary_category=GONE)),
        invalid("an empty object", {}),
        invalid("input that is text", "x"),
        invalid("input that is a list", []),
        invalid("input that is null", None),
        invalid("input that is a number", 5),
        invalid("a URL that is a number", with_(BASE, support_url=5)),
        invalid("a null URL", with_(BASE, marketing_url=None)),
        invalid(
            "several problems come in field order",
            {
                "support_url": "http://x",
                "keywords": "ä" * 51,
                "name": "T",
                "locale": "english",
                "age_rating": {"contests": "x", "gambling": "y"},
                "primary_category": "TOYS",
                "privacy": [{"data_type": ""}],
                "notes": [1],
                "description": "",
            },
        ),
        invalid("a missing field and a bad one", {"name": "T", "support_url": "http://x"}),
    ]
    cases += [
        invalid(f"a URL with {label}", with_(BASE, support_url=url)) for label, url in URL_BAD
    ]
    cases += [
        invalid(f"the marketing URL: {label}", with_(BASE, marketing_url=url))
        for label, url in URL_BAD[:3]
    ]
    cases += [
        invalid(f"the privacy policy URL: {label}", with_(BASE, privacy_policy_url=url))
        for label, url in URL_BAD[:3]
    ]
    cases += [invalid(f"locale {loc!r}", with_(BASE, locale=loc)) for loc in LOCALES_BAD]
    return cases


LAX = [True, False, 0, 1, "0", "1", "false", "False", "FALSE", "true", "True", "TRUE", "yes",
       "Yes", "YES", "no", "No", "NO", "y", "Y", "n", "N", "t", "T", "f", "F", "on", "On", "ON",
       "off", "Off", "OFF", 0.0, 1.0, "", " true", "true ", "maybe", "2", "tru", "oui", "ja", 2,
       -1, 0.5, 1.5, 10, None, [], {}, [True], {"a": 1}]  # fmt: skip


def bool_errors(value: Any, *, in_json: bool = False) -> list[list[dict[str, Any]] | None]:
    """The errors of `value` in three boolean fields: listing, age rating and privacy answer."""
    shapes = [
        with_(BASE, collects_data=value),
        with_(BASE, age_rating={"gambling": value}),
        with_(BASE, privacy=[{"data_type": "x", "linked_to_user": value}]),
    ]
    if in_json:
        return [
            errors_of(lambda s=s: StoreListing.model_validate_json(json.dumps(s))) for s in shapes
        ]
    return [errors_of(lambda s=s: StoreListing.model_validate(s)) for s in shapes]


def lax_cases() -> list[dict[str, Any]]:
    """What each value becomes in a boolean field (`collects_data`); the same in the others."""
    out = []
    for value in LAX:
        built = bool_errors(value)
        kinds = {next((e["type"] for e in b), None) if b else None for b in built}
        if len(kinds) != 1 or built != bool_errors(value, in_json=True):
            raise AssertionError(f"boolean fields or modes disagree on {value!r}")
        entry: dict[str, Any] = {"value": value}
        first = built[0]
        if first is None:
            made = StoreListing.model_validate(with_(BASE, collects_data=value))
            entry["result"] = made.collects_data
        else:
            entry["error"] = {"msg": first[0]["msg"], "type": first[0]["type"]}
        out.append(entry)
    return out


def draft_errors(data: Any) -> list[dict[str, Any]] | None:
    """The errors of `ListingDraft` for the input."""
    return errors_of(lambda: ListingDraft.model_validate(data))


def draft_cases() -> list[dict[str, Any]]:
    """`ListingDraft` knows no URLs: invented ones are dropped, so a store listing made of the
    draft has them empty."""
    inputs = [
        (
            "a draft with invented URLs",
            FULL
            | {
                "support_url": "https://invented.example/help",
                "privacy_policy_url": "https://invented.example/p",
            },
        ),
        ("a draft with only URLs added", BASE | {"marketing_url": "https://invented.example"}),
        (
            "a draft without URLs",
            FULL | {"support_url": GONE, "marketing_url": GONE, "privacy_policy_url": GONE},
        ),
    ]
    out: list[dict[str, Any]] = []
    for name, raw in inputs:
        data = {k: v for k, v in raw.items() if v is not GONE}
        draft = ListingDraft.model_validate(data)
        store = StoreListing(**draft.model_dump())
        out.append({"name": name, "input": data, "draft_json": draft.model_dump_json(indent=2),
                    "store_json": store.model_dump_json(indent=2)})  # fmt: skip
    bad: list[tuple[str, Any]] = [
        ("an invalid draft", with_(BASE, name="T", support_url="http://x")),
        ("a draft that is text", "x"),
    ]
    for name, data in bad:
        out.append({"name": name, "input": data, "errors": draft_errors(data)})
    return out


def facts() -> dict[str, Any]:
    """Names and lists a port needs to hold its own copy against."""
    rating = AgeRating.model_fields
    return {
        "age_rating_fields": [
            {
                "name": n,
                "kind": "boolean" if f.annotation is bool else "frequency",
                "default": f.default,
            }
            for n, f in rating.items()
        ],
        "categories": list(get_args(Category)),
        "frequencies": list(get_args(Frequency)),
        "url_pattern": URL,
        "listing_fields": list(StoreListing.model_fields),
        "draft_fields": list(ListingDraft.model_fields),
    }


def build_listing() -> str:
    """The text of `listing.json`."""
    return dump({
        "facts": facts(), "valid": valid_cases(), "invalid": invalid_cases(),
        "booleans": lax_cases(), "drafts": draft_cases(),
    })  # fmt: skip
