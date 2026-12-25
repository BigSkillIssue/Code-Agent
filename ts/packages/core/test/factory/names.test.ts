// Names, titles, packages and namespaces of a product (card U39). Ports tests/test_app_template.py::
// test_names_and_titles, tests/test_android_template.py::test_names_become_packages and
// tests/test_windows_template.py::test_names_become_namespaces, and checks the name and title validators against
// contracts/golden/templates/rejections.json (exact texts). The Apple app's names (card U41a): apple_template's two
// validators and the Swift name app_template.apple_app makes from a title. Expected API: test/factory/API.md and
// API-U41a.md.
import { describe, expect, it } from "vitest";
import {
  APPS_DOMAIN,
  appleNameProblem,
  bundleProblem,
  FEATURES,
  nameProblem,
  namespaceOf,
  packageOf,
  placed,
  swiftNameOf,
  titleOf,
  titleProblem,
} from "../../src/factory/index.js";
import { type Rejections, readGolden } from "./golden-data.js";

const REJECTIONS = readGolden<Rejections>("rejections.json");

describe("constants", () => {
  it("has the five features in the engine's order and Forge Web's apps domain", () => {
    expect([...FEATURES]).toEqual(["payments", "apple", "android", "windows", "digital_goods"]);
    expect(APPS_DOMAIN).toBe("apps.example.com");
  });
});

describe("rejections.json", () => {
  it("has the cases this port checks", () => {
    expect(REJECTIONS.app_names).toHaveLength(9);
    expect(REJECTIONS.app_titles).toHaveLength(7);
    expect(REJECTIONS.apple_names).toHaveLength(5);
    expect(REJECTIONS.apple_bundle_ids).toHaveLength(5);
    // Decision 5 (stricter than Python's `$`) would clash with a golden case accepting a trailing newline.
    const { app_names, app_titles, apple_names, apple_bundle_ids } = REJECTIONS;
    const all = [...app_names, ...app_titles, ...apple_names, ...apple_bundle_ids].flatMap((c) => c.input);
    expect(all.filter((input) => input.endsWith("\n"))).toEqual([]);
  });

  it.each(REJECTIONS.app_names)("app name $input: $problem", ({ input, problem }) => {
    expect(nameProblem(input[0] ?? "")).toBe(problem);
  });

  it.each(REJECTIONS.app_titles)("app title $input: $problem", ({ input, problem }) => {
    expect(titleProblem(input[0] ?? "")).toBe(problem);
  });

  it.each(REJECTIONS.apple_names)("Swift name $input: $problem", ({ input, problem }) => {
    expect(appleNameProblem(input[0] ?? "")).toBe(problem);
  });

  it.each(REJECTIONS.apple_bundle_ids)("bundle id $input: $problem", ({ input, problem }) => {
    expect(bundleProblem(input[0] ?? "")).toBe(problem);
  });
});

describe("names and titles", () => {
  it("accepts slugs and plain titles and refuses the rest", () => {
    // test_names_and_titles
    expect(nameProblem("tally-notes")).toBeNull();
    for (const wrong of ["Tally", "1app", "a_b", "", "x".repeat(41)]) {
      expect(nameProblem(wrong), wrong).toBeTruthy();
    }
    expect(titleOf("tally-notes")).toBe("Tally Notes");
    expect(titleProblem("Tally Notes 2")).toBeNull();
    for (const wrong of ['Say "hi"', "Café", "<b>", " leading"]) {
      expect(titleProblem(wrong), wrong).toBeTruthy();
    }
  });

  it("refuses a name that ends in a newline (decision 5: stricter than Python, the name goes into paths)", () => {
    expect(nameProblem("abc")).toBeNull();
    expect(nameProblem("abc\n")).toBeTruthy();
  });

  it("makes titles from slugs as Python's capitalize does", () => {
    expect(titleOf("x")).toBe("X");
    expect(titleOf("a")).toBe("A");
    expect(titleOf("9-lives")).toBe("9 Lives");
    expect(titleOf("9lives")).toBe("9lives");
    expect(titleOf("my-app-2-go")).toBe("My App 2 Go");
    expect(titleOf("a--b")).toBe("A B");
  });
});

describe("Android packages", () => {
  it("turns names into packages and moves sources into the package's folder", () => {
    // test_names_become_packages
    expect(packageOf("tally-notes")).toBe("com.example.tallynotes");
    expect(packageOf("9lives")).toBe("com.example.app9lives");
    expect(placed("app/src/main/java/app/Store.kt", "com.example.x")).toBe(
      "app/src/main/java/com/example/x/Store.kt",
    );
    expect(placed("app/build.gradle.kts", "com.example.x")).toBe("app/build.gradle.kts");
  });

  it("keeps test sources in the test tree and handles the golden variants' names", () => {
    expect(placed("app/src/test/java/app/AccountFormTest.kt", "com.example.x")).toBe(
      "app/src/test/java/com/example/x/AccountFormTest.kt",
    );
    expect(packageOf("9-lives")).toBe("com.example.app9lives");
    expect(packageOf("my-app-2-go")).toBe("com.example.myapp2go");
    expect(packageOf("a")).toBe("com.example.a");
  });
});

describe("Windows namespaces", () => {
  it("turns titles into namespaces", () => {
    // test_names_become_namespaces
    expect(namespaceOf("Tally Notes")).toBe("TallyNotes");
    expect(namespaceOf("9 lives")).toBe("App9Lives");
    expect(namespaceOf("shop-app")).toBe("ShopApp");
  });

  it("handles the golden variants' titles and cuts at 40 characters", () => {
    expect(namespaceOf("Nine Lives 2")).toBe("NineLives2");
    expect(namespaceOf("My App - 2 Go")).toBe("MyApp2Go");
    expect(namespaceOf("A")).toBe("A");
    expect(namespaceOf("1")).toBe("App1");
    expect(namespaceOf("a".repeat(60))).toBe(`A${"a".repeat(39)}`);
    expect(namespaceOf("x y".repeat(20))).toBe(`X${"Yx".repeat(19)}Y`.slice(0, 40));
  });
});

describe("Swift names of a product's Apple app", () => {
  // Expected values from Python's apple_app (the first lines, which name the Swift module)
  it.each([
    ["Tally Notes", "TallyNotes"],
    ["Nine Lives 2", "NineLives2"],
    ["My App - 2 Go", "MyApp2Go"],
    ["Trailing - ", "Trailing"],
    ["A", "A"],
  ])("joins the words of %j to %s", (title, swift) => {
    expect(swiftNameOf(title)).toBe(swift);
  });

  it.each([
    ["iOS Notes", "IosNotes"],
    ["TALLY", "Tally"],
    ["my APP-2 go", "MyApp2Go"],
    ["tally2GO", "Tally2go"],
  ])("lowers the capitals inside a word, unlike the Windows namespace: %j to %s", (title, swift) => {
    expect(swiftNameOf(title)).toBe(swift);
  });

  it.each([
    ["9 Lives", "App9Lives"],
    ["9lives", "App9lives"],
    ["2nd Place", "App2ndPlace"],
    ["1", "App1"],
    ["", "App"],
  ])("puts App before a name that starts with no letter: %j to %s", (title, swift) => {
    expect(swiftNameOf(title)).toBe(swift);
  });

  it("cuts at 30 characters, before and after App is put in front", () => {
    expect(swiftNameOf("x".repeat(40))).toBe(`X${"x".repeat(29)}`);
    expect(swiftNameOf("ab ".repeat(20))).toBe("Ab".repeat(15));
    expect(swiftNameOf("9".repeat(40))).toBe(`App${"9".repeat(27)}`);
    expect(swiftNameOf(`1 ${"ab ".repeat(20)}`)).toBe(`App1${"Ab".repeat(13)}`);
  });

  it("gives a valid Swift name for every title the title check accepts", () => {
    // Titles outside ASCII never get here: titleProblem refuses them, so what swiftNameOf makes of them (Python's
    // isalpha and capitalize know Unicode) is left open, as for namespaceOf in U39.
    expect(titleProblem("\u00c9lan")).toBeTruthy();
    for (const title of ["Tally Notes", "9 Lives", "0", "a-b", "Z".repeat(60), "9".repeat(60), "x - 1"]) {
      expect(titleProblem(title), title).toBeNull();
      expect(appleNameProblem(swiftNameOf(title)), title).toBeNull();
    }
  });
});
