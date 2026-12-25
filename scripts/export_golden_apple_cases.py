"""The inputs of the golden Apple data: parser, report, scheme and simulator cases.

The xcodebuild outputs are written to look like Xcode's (they are not recordings of a real Mac).
"""

from dataclasses import dataclass
from typing import Any

from forge.ports import AppleBuildResult, AppleIssue


@dataclass
class ParseCase:
    """One input of `parse_build`."""

    name: str
    out: str
    ok: bool = False
    platform: Any = "ios"
    action: Any = "build"
    scheme: str = "Demo"
    artifact: str = ""
    note: str = ""


COMMAND = (
    "Command line invocation:\n"
    "    /Applications/Xcode.app/Contents/Developer/usr/bin/xcodebuild -project Demo.xcodeproj "
    '-scheme Demo_iOS -destination "generic/platform=iOS Simulator" build\n\n'
    "Build settings from command line:\n    CODE_SIGNING_ALLOWED = NO\n\n"
    "--- xcodebuild: WARNING: Using the first of multiple matching destinations:\n"
    "User defaults from command line:\n    IDEFileSystemSynchronized = YES\n\n"
)
COMPILE = (
    "CompileSwiftSources normal arm64 com.apple.xcode.tools.swift.compiler (in target 'Demo' "
    "from project 'Demo')\n    cd /Users/builder/Demo\n"
    "    /Applications/Xcode.app/Contents/Developer/Toolchains/XcodeDefault.xctoolchain/usr/bin/"
    "swiftc -module-name Demo -Onone -enforce-exclusivity=checked\n"
)
FAILED = (
    COMPILE
    + "/Users/builder/Demo/Sources/ContentView.swift:12:9: error: cannot find 'counter' in scope\n"
    "        counter += 1\n        ^~~~~~~\n"
    "/Users/builder/Demo/Sources/Model.swift:4:7: warning: variable 'unused' was never used; "
    "consider replacing with '_' or removing it\n"
    "    var unused = 1\n    ~~~ ^\n"
    "/Users/builder/Demo/Sources/Model.swift:4:7: note: remove the unused variable\n"
    "error: emit-module command failed with exit code 1 (use -v to see invocation)\n"
    "\n** BUILD FAILED **\n\n\nThe following build commands failed:\n"
    "\tSwiftEmitModule normal arm64 Emitting\\ module\\ for\\ Demo (in target 'Demo')\n"
    "(1 failure)\n"
)
TESTED = (
    "Test Suite 'All tests' started at 2026-12-25 10:00:00.000.\n"
    "Test Suite 'DemoTests.xctest' started at 2026-12-25 10:00:00.001.\n"
    "Test Suite 'CounterTests' started at 2026-12-25 10:00:00.001.\n"
    "Test Case '-[DemoTests.CounterTests testIncrement]' started.\n"
    "Test Case '-[DemoTests.CounterTests testIncrement]' passed (0.001 seconds).\n"
    "Test Case '-[DemoTests.CounterTests testReset]' started.\n"
    "/Users/builder/Demo/Tests/CounterTests.swift:21: error: "
    '-[DemoTests.CounterTests testReset] : XCTAssertEqual failed: ("1") is not equal to ("0")\n'
    "Test Case '-[DemoTests.CounterTests testReset]' failed (0.002 seconds).\n"
    "Test Suite 'CounterTests' failed at 2026-12-25 10:00:00.004.\n"
    "\t Executed 2 tests, with 1 failure (0 unexpected) in 0.003 (0.003) seconds\n"
    "Test Suite 'DemoTests.xctest' failed at 2026-12-25 10:00:00.004.\n"
    "\t Executed 2 tests, with 1 failure (0 unexpected) in 0.003 (0.004) seconds\n"
    "Test Suite 'All tests' failed at 2026-12-25 10:00:00.004.\n"
    "\t Executed 2 tests, with 1 failure (0 unexpected) in 0.003 (0.005) seconds\n"
    "\n** TEST FAILED **\n"
)
SIGNING = (
    'error: Signing for "Demo" requires a development team. Select a development team in the '
    "Signing & Capabilities editor. (in target 'Demo' from project 'Demo')\n"
    "xcodebuild: error: Failed to build project Demo with scheme Demo_iOS.\n"
    "\t Reason: This scheme builds nothing\n"
)
LINKER = (
    "Ld /Users/builder/Demo/build/Demo normal arm64\n"
    "ld: Undefined symbols for architecture arm64\n"
    "clang: error: linker command failed with exit code 1 (use -v to see invocation)\n"
    "/Users/builder/Demo/Sources/Legacy.m:3:10: fatal error: 'Missing.h' file not found\n"
    "** BUILD FAILED **\n"
)
SWIFT_TESTING = (
    "\u25c7 Test run started.\n\u25c7 Testing Library Version: 1400\n"
    "\u25c7 Suite Counter started.\n\u25c7 Test increments() started.\n"
    "\u2714 Test increments() passed after 0.001 seconds.\n"
    "\u2714 Suite Counter passed after 0.002 seconds.\n"
    "\u2714 Test run with 2 tests passed after 0.003 seconds.\n"
    "** TEST SUCCEEDED **\n"
)


def lines(count: int, prefix: str = "line") -> str:
    """`count` numbered log lines."""
    return "".join(f"{prefix} {n}\n" for n in range(1, count + 1))


PARSE_CASES = [
    ParseCase("empty output", "", ok=True),
    ParseCase("only blank lines", "\n  \n\t\n"),
    ParseCase("a green build", "** BUILD SUCCEEDED **\n", ok=True),
    ParseCase("a real-looking failed build", COMMAND + FAILED, scheme="Demo_iOS"),
    ParseCase("a real-looking failed test run", COMMAND + TESTED, action="test", scheme="Demo_iOS"),
    ParseCase("signing and plain errors", SIGNING),
    ParseCase("linker and fatal errors are not messages", LINKER),
    ParseCase(
        "a green Mac archive",
        COMMAND + "** ARCHIVE SUCCEEDED **\n",
        ok=True,
        platform="macos",
        action="archive",
        scheme="Demo_macOS",
        artifact="<data>/archives/Demo_macOS-macos.xcarchive",
    ),
    ParseCase(
        "Swift Testing counts no tests",
        SWIFT_TESTING,
        ok=True,
        action="test",
        note="tests_run stays 0: only XCTest's `Executed N tests` line is read",
    ),
    ParseCase("XCTest and Swift Testing together", TESTED + SWIFT_TESTING, action="test"),
    ParseCase(
        "column is optional and the message is stripped",
        "/a/b.swift:1:2: error: x\n/a/b.swift:3: warning:  spaced  \n",
    ),
    ParseCase("plain messages", "error: top\nwarning: w\nxcodebuild: error: bad\n"),
    ParseCase(
        "plain message with only blanks",
        "error:  \nwarning:\t\n",
        note="`.+` matches the blanks, strip() leaves an empty message",
    ),
    ParseCase(
        "lines that are not messages",
        "  error: indented\n/a:b/c.swift:1:1: error: colon path\n"
        "/a/b.m:1:1: fatal error: 'x.h' file not found\n"
        "clang: error: linker command failed\n/a/b.swift:1:1: note: a note\n"
        "Error: capital\nwarning:no space\nrelative/a.swift:1:1: error: relative path\n"
        "xcodebuild: warning: no prefix for warnings\n",
    ),
    ParseCase("a space in the path is fine", "/a b/c.swift:1:1: error: space path\n"),
    ParseCase("non-ASCII path and message", "/Users/josé/Demo/Ünï.swift:7:1: error: größer ✓\n"),
    ParseCase(
        "Arabic-Indic digits are digits in Python",
        "/a/b.swift:\u0661\u0662:3: error: arabic digits\n",
        note="Python's \\d is Unicode; JS's is not",
    ),
    ParseCase(
        "a line number beyond 2^53",
        "/a/b.swift:99999999999999999999:1: error: huge\n",
        note="the number does not survive JSON.parse; compare as text or skip",
    ),
    ParseCase("line number with leading zeros", "/a/b.swift:007:1: warning: zeros\n"),
    ParseCase(
        "each message once, in order",
        "/a/b.swift:1:1: error: x\n/a/b.swift:2:1: warning: w\n/a/b.swift:1:9: error: x\n"
        "/a/b.swift:1:1: error: x\n/a/b.swift:3:1: error: x\nerror: x\nerror: x\n"
        "/a/b.swift:1:1: warning: x\n/c/d.swift:1:1: error: x\n/a/b.swift:2:1: warning: w\n",
    ),
    ParseCase(
        "the last test count counts",
        "\t Executed 3 tests, with 1 failure (0 unexpected) in 1 (1) seconds\n"
        "\t Executed 1 test, with 0 failures (0 unexpected) in 1 (1) seconds\n"
        "\t Executed 4 tests, with 1 failures (0 unexpected) in 1 (1) seconds\n",
        action="test",
    ),
    ParseCase("a singular test", "Executed 1 test, with 1 failure\n", action="test"),
    ParseCase("test counts without counts", "Executed no tests\nExecuted 3 tests, with failures\n"),
    ParseCase("test counts in the middle of a line", "xx Executed 12 tests, with 3 failures yy\n"),
    ParseCase(
        "CRLF lines", "x\r\n/a/b.swift:1:2: error: x\r\nExecuted 2 tests, with 0 failures\r\ny\r\n"
    ),
    ParseCase(
        "every Python line break",
        "a\x0bb\x0cc\u2028d\x85e\x1cf\x1dg\x1eh\u2029i\rj\n\n  \n",
        ok=True,
        note="str.splitlines breaks at these, so does log_tail",
    ),
    ParseCase(
        "a message with a line break inside",
        "/a/b.swift:1:1: error: first\u2028second\nwarning: one\x85two\n",
    ),
    ParseCase("59 log lines", lines(59), ok=True),
    ParseCase("60 log lines", lines(60), ok=True),
    ParseCase("61 log lines", lines(61), ok=True),
    ParseCase(
        "a long log keeps its early error and the last 60 lines",
        "/a/b.swift:1:1: error: early\n" + lines(200) + "** BUILD FAILED **\n",
    ),
    ParseCase("surrounding blanks are cut off the log", "\n\n  first\nlast  \n\n\n"),
    ParseCase(
        "an archive that failed has no artifact",
        FAILED,
        action="archive",
        platform="watchos",
        scheme="Demo_watchOS",
    ),
    ParseCase(
        "an artifact is passed through",
        "** ARCHIVE SUCCEEDED **",
        ok=True,
        action="archive",
        platform="ipados",
        scheme="Demo_iOS",
        artifact="<data>/archives/Demo_iOS-ipados-7.xcarchive",
    ),
]


def issue(sev: Any, message: str, file: str = "", line: int = 0) -> AppleIssue:
    """A build message."""
    return AppleIssue(severity=sev, message=message, file=file, line=line)


def result(issues: list[AppleIssue], **kwargs: Any) -> AppleBuildResult:
    """A build result with defaults for what a case does not care about."""
    fields: dict[str, Any] = {"ok": False, "platform": "ios", "action": "build", "scheme": "Demo"}
    return AppleBuildResult(**(fields | kwargs | {"issues": issues}))


ROOT = "/p/Demo"
MANY = [issue("error", f"error {n}", f"{ROOT}/Sources/F{n}.swift", n) for n in range(1, 34)]
MANY += [issue("warning", f"warning {n}", f"{ROOT}/Sources/W{n}.swift", n) for n in range(1, 17)]
REPORT_CASES: list[tuple[str, AppleBuildResult, str]] = [
    ("green build", result([], ok=True), ROOT),
    (
        "green build with warnings",
        result([issue("warning", "w", f"{ROOT}/A.swift", 3)], ok=True),
        ROOT,
    ),
    ("green tests", result([], ok=True, action="test", tests_run=5, tests_failed=0), ROOT),
    (
        "red tests with a log",
        result(
            [issue("error", "XCTAssertEqual failed", f"{ROOT}/Tests/T.swift", 21)],
            action="test",
            tests_run=2,
            tests_failed=1,
            log_tail="line a\r\nline b\n** TEST FAILED **",
        ),
        ROOT,
    ),
    ("red build without a log", result([issue("error", "boom")]), ROOT),
    ("a failed build with a log and no messages", result([], log_tail="only the log"), ROOT),
    ("a green build does not show its log", result([], ok=True, log_tail="hidden"), ROOT),
    (
        "archive",
        result(
            [],
            ok=True,
            action="archive",
            platform="macos",
            scheme="Demo_macOS",
            artifact="<data>/archives/Demo_macOS-macos.xcarchive",
        ),
        ROOT,
    ),
    (
        "a failed archive",
        result([issue("error", "no team")], action="archive", platform="watchos", scheme="W"),
        ROOT,
    ),
    ("33 errors and 16 warnings", result(MANY), ROOT),
    ("30 errors and 15 warnings", result(MANY[:30] + MANY[33:48]), ROOT),
    ("31 errors", result(MANY[:31]), ROOT),
    ("16 warnings", result(MANY[33:49]), ROOT),
    (
        "a log of 100 lines shows 40",
        result([], log_tail="\n".join(f"log {n}" for n in range(1, 101))),
        ROOT,
    ),
    ("a log of 40 lines", result([], log_tail="\n".join(f"log {n}" for n in range(1, 41))), ROOT),
    (
        "paths outside the root",
        result(
            [
                issue("error", "other project", "/q/Other/A.swift", 1),
                issue("error", "sibling with the same start", f"{ROOT}Extra/B.swift", 2),
                issue("error", "inside", f"{ROOT}/Sources/C.swift", 3),
            ]
        ),
        ROOT,
    ),
    (
        "a path with dots stays lexical",
        result([issue("error", "dots", f"{ROOT}/../x/A.swift", 4)]),
        ROOT,
    ),
    ("the root itself", result([issue("warning", "root", ROOT, 1)]), ROOT),
    (
        "a root with a trailing slash",
        result([issue("error", "x", f"{ROOT}/A.swift", 1)]),
        ROOT + "/",
    ),
    ("a relative path", result([issue("error", "rel", "rel/A.swift", 1)]), ROOT),
    ("line 0", result([issue("warning", "no line", f"{ROOT}/A.swift", 0)]), ROOT),
    (
        "a message without a file",
        result([issue("error", "plain"), issue("warning", "plain w")]),
        ROOT,
    ),
    (
        "errors come before warnings",
        result(
            [
                issue("warning", "w1", f"{ROOT}/A.swift", 1),
                issue("error", "e1", f"{ROOT}/A.swift", 2),
                issue("warning", "w2"),
                issue("error", "e2"),
            ]
        ),
        ROOT,
    ),
    ("non-ASCII", result([issue("error", "größer ✓", f"{ROOT}/Ünï.swift", 1)]), ROOT),
]

SCHEME_LISTS = [
    [],
    ["Machine"],
    ["Only"],
    ["A", "B"],
    ["App", "Mac_Tools"],
    ["App_iOS", "App_macOS"],
    ["Demo_iOS", "Demo_macOS", "Demo_watchOS"],
    ["Stopwatch_iOS", "Stopwatch_watchOS"],
    ["Stopwatch", "Stopwatch Watch App"],
    ["Notes", "NotesWidget", "Notes_iPad"],
    ["App_iPhone", "App_iPad"],
    ["App_iOS", "App_iPad"],
    ["APP_MACOS", "app_ios"],
    ["iOS App", "macOS App", "watchOS App"],
    ["MacApp", "iosApp"],
    ["Zed", "Alpha", "Mid"],
    ["Tests_iOS_Tests", "Tests_iOS"],
    ["Watch", "Mac", "iPhone"],
    ["Tally", "Tally Mac", "Tally iOS", "Tally Watch App"],
    ["ünï_iOS", "ünï_macOS"],
]
LISTED = {"project": {"name": "Demo", "schemes": ["Demo_iOS", "Demo_macOS"]}}
SCHEME_CASES: list[tuple[str, Any, int, str]] = [
    ("a project listing", LISTED, 0, "macos"),
    (
        "a workspace listing",
        {"workspace": {"name": "W", "schemes": ["W_iOS", "W_macOS"]}},
        0,
        "ios",
    ),
    (
        "a workspace wins over a project",
        {"workspace": {"schemes": ["Ws"]}, "project": {"schemes": ["Ps"]}},
        0,
        "ios",
    ),
    (
        "an empty workspace falls back to the project",
        {"workspace": {}, "project": {"schemes": ["Ps"]}},
        0,
        "ios",
    ),
    ("a list without schemes", {"project": {"name": "Demo"}}, 0, "ios"),
    ("an empty object", {}, 0, "ios"),
    ("no output at all", "", 0, "ios"),
    ("numbers are made text", {"project": {"schemes": [1, 2]}}, 0, "ios"),
    ("one scheme is taken", {"project": {"schemes": ["Only"]}}, 0, "watchos"),
    ("two unrelated schemes", {"project": {"schemes": ["Alpha", "Beta"]}}, 0, "ios"),
    (
        "a failing list",
        "xcodebuild: error: 'Demo.xcodeproj' does not exist.\nsecond line",
        66,
        "ios",
    ),
    ("a failing list without output", "", 1, "ios"),
    ("a failing list with a long last line", "x" * 400, 1, "ios"),
]

RUNTIMES = [
    "com.apple.CoreSimulator.SimRuntime.iOS-18-2",
    "com.apple.CoreSimulator.SimRuntime.iOS-18-2-1",
    "com.apple.CoreSimulator.SimRuntime.iOS-18",
    "com.apple.CoreSimulator.SimRuntime.iOS-18-10",
    "com.apple.CoreSimulator.SimRuntime.watchOS-11-2",
    "x",
    "",
    "iOS-17-5",
    "a.b.c.iOS-9",
    "com.apple.CoreSimulator.SimRuntime.iOS-18-0",
    "com.apple.CoreSimulator.SimRuntime.xrOS-2-1",
]


def dev(name: str, udid: str, **extra: Any) -> dict[str, Any]:
    """A simctl device entry."""
    return {"name": name, "udid": udid, "state": "Shutdown", "isAvailable": True} | extra


def sim(**runtimes: list[Any]) -> dict[str, Any]:
    """A `simctl list devices available --json` answer; `iOS_18_2` stands for the long key."""
    keys = {k: "com.apple.CoreSimulator.SimRuntime." + k.replace("_", "-") for k in runtimes}
    return {"devices": {keys[k]: v for k, v in runtimes.items()}}


FULL = sim(
    iOS_17_5=[dev("iPhone 15", "OLD1"), dev("iPhone 16", "OLD16")],
    iOS_18_2=[dev("iPhone 16", "PHONE"), dev("iPhone 16 Pro", "PRO"),
              dev("iPad Pro 13-inch (M4)", "TABLET"), dev("iPad Air 11-inch (M2)", "AIR")],
    watchOS_11_2=[dev("Apple Watch Series 10 (46mm)", "WATCH"),
                  dev("Apple Watch Series 9 (45mm)", "WATCH9")],
)  # fmt: skip
DEVICE_CASES: list[tuple[str, Any, str, str | None, dict[str, str] | None]] = [
    ("the configured iPhone, one runtime", sim(iOS_18_2=[dev("iPhone 16", "ONE")]), "ios", None,
     None),
    ("the configured iPhone", FULL, "ios", None, None),
    ("the first of two with the wanted name wins, not the newest", FULL, "ios", "iPhone 16", None),
    ("a wanted name that is the second one in its runtime", FULL, "ios", "iPhone 16 Pro", None),
    ("the configured iPad", FULL, "ipados", None, None),
    ("the configured Watch", FULL, "watchos", None, None),
    ("a wanted name overrides the configured one", FULL, "ios", "iPhone 15", None),
    ("an empty wanted name counts as none", FULL, "ios", "", None),
    ("a wanted name that does not exist", FULL, "ios", "iPhone 99", None),
    ("a wanted name with quotes", FULL, "ios", "iPhone 'X'", None),
    ("a wanted name with both quotes", FULL, "ios", "a'b\"c", None),
    ("a wanted name with a backslash and a newline", FULL, "ios", "a\\b\nc", None),
    ("a wanted name with non-ASCII", FULL, "ios", "iPhone größer \u00e9 \U0001f600", None),
    ("a wanted name of another family is taken as is", FULL, "ios", "iPad Pro 13-inch (M4)", None),
    ("wanted names are not matched by case", FULL, "ios", "iphone 16", None),
    ("the family's newest when the configured name is missing", sim(
        iOS_17_5=[dev("iPhone 15", "OLD1")], iOS_18_2=[dev("iPhone 16e", "E")]),
     "ios", None, None),
    ("family order within one runtime is the file order", sim(
        iOS_18_2=[dev("iPhone 16 Pro", "B"), dev("iPhone 16 Plus", "A")]), "ios", None,
     {"ios": "none"}),
    ("a newer runtime listed first or last", sim(
        iOS_18_10=[dev("iPhone A", "TEN")], iOS_18_2=[dev("iPhone B", "TWO")],
        iOS_18=[dev("iPhone C", "BARE")]), "ios", None, {"ios": "none"}),
    ("a runtime with more numbers is newer", sim(
        iOS_18_2=[dev("iPhone A", "SHORT")], iOS_18_2_1=[dev("iPhone B", "LONG")]),
     "ios", None, {"ios": "none"}),
    ("an equal runtime keeps the file order", sim(
        iOS_18_2=[dev("iPhone A", "FIRST")], iOS_18_2_0=[dev("iPhone B", "SECOND")]),
     "ios", None, {"ios": "none"}),
    ("unavailable devices are skipped", sim(iOS_18_2=[
        dev("iPhone 16", "GONE", isAvailable=False), dev("iPhone 16", "HERE")]),
     "ios", None, None),
    ("a missing isAvailable counts as available", sim(iOS_18_2=[
        {"name": "iPhone 16", "udid": "NOFLAG"}]), "ios", None, None),
    ("a null isAvailable counts as unavailable", sim(iOS_18_2=[
        dev("iPhone 16", "NULL", isAvailable=None)]), "ios", None, None),
    ("entries that are not objects are skipped", sim(iOS_18_2=[
        "iPhone 16", 5, None, ["x"], dev("iPhone 16", "OBJ")]), "ios", None, None),
    ("a device without a name can only be chosen by the family", sim(iOS_18_2=[
        {"udid": "NONAME"}, dev("iPhone 16", "HAS")]), "ios", None, {"ios": "none"}),
    ("other runtimes are ignored", sim(
        tvOS_18=[dev("iPhone 16", "TV")], xrOS_2=[dev("iPhone 16", "XR")],
        watchOS_11=[dev("iPhone 16", "W")]), "ios", None, None),
    ("iPad also uses the iOS runtimes and no iPhone", sim(
        iOS_18_2=[dev("iPhone 16", "PHONE")]), "ipados", None, None),
    ("a Watch is not found in the iOS runtimes", sim(
        iOS_18_2=[dev("Apple Watch Series 10", "W")]), "watchos", None, None),
    ("the Mac has no simulator", FULL, "macos", None, None),
    ("the Mac has no simulator even with a name", FULL, "macos", "Mac", None),
    ("no devices at all", {"devices": {}}, "ios", None, None),
    ("no answer", "", "ios", None, None),
    ("an empty object", {}, "ios", None, None),
    ("no iPad installed", sim(iOS_18_2=[dev("iPhone 16", "P")]), "ipados", "iPad Pro", None),
    ("a configured name of another platform", FULL, "ios", None, {"ipados": "iPad Air"}),
    ("custom configured names", FULL, "ipados", None, {"ipados": "iPad Air 11-inch (M2)"}),
    ("a custom configuration without the platform", FULL, "watchos", None, {"ios": "iPhone 15"}),
    ("an empty configuration", FULL, "ios", None, {}),
    ("a udid that looks like a UUID", sim(iOS_18_2=[dev(
        "iPhone 16", "2A7C0E64-1F0B-4C5F-9B1B-3D0B3F2C8E11")]), "ios", None, None),
]  # fmt: skip
