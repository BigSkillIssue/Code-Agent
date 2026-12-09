// The Android and Windows apps of a full-stack product (card U39), read through appFiles. Ports
// tests/test_android_template.py and tests/test_windows_template.py; their CLI tests (test_forge_app_new_*) have
// no TS CLI yet, their file checks are in write-app.test.ts. XML (ElementTree in Python) is read by ./xml.ts.
import { createHash } from "node:crypto";
import { parse as parseToml } from "smol-toml";
import { describe, expect, it } from "vitest";
import { fileOf, text } from "./golden-data.js";
import {
  android,
  at,
  expectBalancedBraces,
  type JsonObject,
  json,
  made,
  read,
  toml,
  windows,
} from "./template-files.js";
import { findText, iterElements, parseXml } from "./xml.js";

const XML = [".csproj", ".slnx", ".props", ".xaml", ".manifest", ".pubxml"];
const WRAPPER_SHA256 = "7d3a4ac4de1c32b59bc6a4eb8ecb8e612ccd0cf1ae1e99f66902da64df296172";

describe("the Android app (test_android_template.py)", () => {
  it("fills every placeholder and every file parses", async () => {
    // test_every_placeholder_is_filled_and_every_file_parses
    const files = await android();
    for (const [path, data] of files) {
      if (path.endsWith(".jar")) {
        continue;
      }
      const source = text(data);
      expect(source.includes("@@"), path).toBe(false);
      if (path.endsWith(".toml")) {
        expect(() => parseToml(source), path).not.toThrow();
      } else if (path.endsWith(".xml")) {
        expect(() => parseXml(source), path).not.toThrow();
      } else if (path.endsWith(".kt") || path.endsWith(".kts")) {
        expectBalancedBraces(path, source);
      }
    }
    expect(files.has("app/src/main/java/com/example/tallynotes/MainActivity.kt")).toBe(true);
    expect(
      read(files, "app/src/main/java/com/example/tallynotes/Server.kt").startsWith(
        "package com.example.tallynotes\n",
      ),
    ).toBe(true);
    expect(read(files, "app/src/main/res/values/strings.xml")).toContain(
      '<string name="app_name">Tally Notes</string>',
    );
    expect(read(files, "settings.gradle.kts")).toContain('rootProject.name = "tally-notes"');
  });

  it("generates the client from the snapshot and points at staging", async () => {
    // test_the_client_is_generated_from_the_snapshot_and_points_at_staging
    const files = await android();
    const build = read(files, "app/build.gradle.kts");
    expect(build).toContain('rootProject.file("../server/openapi.json")');
    expect(build).toContain('generatorName.set("kotlin")');
    expect(build).toContain("dependsOn(generateApi)");
    expect(build).toContain('"API_STAGING", "\\"https://tally-notes.staging.apps.forge.test\\""');
    expect(build).toContain('"API_PRODUCTION", "\\"https://tally-notes.apps.forge.test\\""');
    const server = read(files, "app/src/main/java/com/example/tallynotes/Server.kt");
    expect(server).toContain("CookieJar");
    expect(server).toContain(
      "if (BuildConfig.DEBUG) BuildConfig.API_STAGING else BuildConfig.API_PRODUCTION",
    );
  });

  it("signs in and deletes the account in the app", async () => {
    // test_signing_in_and_deleting_the_account_work_in_the_app
    const files = await android();
    const screen = read(files, "app/src/main/java/com/example/tallynotes/MainActivity.kt");
    expect(screen).toContain("deleteAccountApiAccountDelete(DeleteAccount(password))");
    expect(screen).toContain("signInApiAuthLoginPost(SignIn(email, password))");
    expect(screen).toContain('Text("Delete my account")');
    expect(read(files, "app/src/main/AndroidManifest.xml")).toContain("android.permission.INTERNET");
  });

  it("pins every version and uses Gradle's own wrapper", async () => {
    // test_every_version_is_pinned_and_the_wrapper_is_gradles_own
    const files = await android();
    const catalog = toml(files, "gradle/libs.versions.toml");
    for (const [name, version] of Object.entries(at(catalog, "versions") as JsonObject)) {
      expect(/^\d+\.\d+(\.\d+)?$/.test(String(version)), `${name} is not pinned: ${String(version)}`).toBe(
        true,
      );
    }
    for (const [name, library] of Object.entries(at(catalog, "libraries") as JsonObject)) {
      const version = at(library, "version");
      const pinned = typeof version === "object" && version !== null && "ref" in version;
      expect(pinned || name.startsWith("compose-"), name).toBe(true);
    }
    const wrapper = read(files, "gradle/wrapper/gradle-wrapper.properties");
    expect(wrapper).toContain("gradle-8.11.1-bin.zip");
    expect(wrapper).toContain("distributionSha256Sum=");
    const jar = fileOf(files, "gradle/wrapper/gradle-wrapper.jar");
    expect(createHash("sha256").update(jar).digest("hex")).toBe(WRAPPER_SHA256);
    expect(read(files, "gradlew").startsWith("#!/bin/sh")).toBe(true);
    expect(Buffer.from(fileOf(files, "gradlew.bat")).includes("\r\n")).toBe(true);
    expect(read(files, ".gitattributes")).toContain("gradlew.bat text eol=crlf");
    for (const [path, data] of files) {
      if (!path.endsWith(".bat") && !path.endsWith(".jar")) {
        expect(Buffer.from(data).includes("\r\n"), path).toBe(false);
      }
    }
  });

  it("switches to Play Billing for digital goods, without a web checkout", async () => {
    // test_digital_goods_switch_the_android_app_to_play_billing_without_a_web_checkout
    const plain = await android();
    expect([...plain.keys()].filter((path) => path.endsWith("Store.kt"))).toEqual([]);
    expect(read(plain, "app/build.gradle.kts")).not.toContain("billing");
    const paid = await android("payments", "digital_goods");
    const store = read(paid, "app/src/main/java/com/example/tallynotes/Store.kt");
    expect(store).toContain("BillingClient.newBuilder");
    expect(store).toContain("acknowledgePurchase");
    const build = read(paid, "app/build.gradle.kts");
    expect(build).toContain("implementation(libs.billing)");
    expect(build).toContain('mapOf("FILTER" to "tag:account|auth|moderation")');
  });
});

describe("the Windows app (test_windows_template.py)", () => {
  it("fills every placeholder and every file parses", async () => {
    // test_every_placeholder_is_filled_and_every_file_parses
    const files = await windows();
    for (const [path, data] of files) {
      if (path.endsWith(".ico")) {
        continue;
      }
      const source = text(data);
      expect(source.includes("@@"), path).toBe(false);
      expect(source.includes("\r\n"), path).toBe(false);
      if (XML.some((suffix) => path.endsWith(suffix))) {
        expect(() => parseXml(source), path).not.toThrow();
      } else if (path.endsWith(".json")) {
        expect(() => JSON.parse(source), path).not.toThrow();
      } else if (path.endsWith(".cs")) {
        expectBalancedBraces(path, source);
        expect(source, path).toContain("namespace TallyNotes");
      }
    }
    for (const path of ["App.slnx", "App/App.csproj", "Core/Core.csproj", "Tests/Tests.csproj"]) {
      expect(files.has(path), path).toBe(true);
    }
    expect(read(files, "App/App.csproj")).toContain("<AssemblyName>TallyNotes</AssemblyName>");
  });

  it("generates the client from the snapshot and points at staging", async () => {
    // test_the_client_is_generated_from_the_snapshot_and_points_at_staging
    const files = await windows();
    const core = read(files, "Core/Core.csproj");
    expect(core).toContain("../../server/openapi.json");
    expect(core).toContain("dotnet tool run kiota");
    expect(core).toContain("<KiotaArgs>generate --language CSharp");
    expect(core).not.toContain("--exclude-path");
    expect(at(json(files, ".config/dotnet-tools.json"), "tools", "microsoft.openapi.kiota", "version")).toBe(
      "1.35.0",
    );
    const server = read(files, "Core/Server.cs");
    expect(server).toContain('new("https://tally-notes.staging.apps.forge.test")');
    expect(server).toContain('new("https://tally-notes.apps.forge.test")');
    expect(read(files, ".gitignore")).toContain("Core/Api/");
  });

  it("signs in and deletes the account in the app", async () => {
    // test_signing_in_and_deleting_the_account_work_in_the_app
    const files = await windows();
    const account = read(files, "Core/Account.cs");
    expect(account).toContain("client.Api.Auth.Login.PostAsync(new SignIn");
    expect(account).toContain("client.Api.Account.DeleteAsync(new DeleteAccount");
    const window = read(files, "App/MainWindow.xaml.cs");
    expect(window).toContain("Account.SignInAsync");
    expect(window).toContain("Account.DeleteAsync");
    expect(read(files, "App/MainWindow.xaml")).toContain('Content="Delete my account"');
    const tests = read(files, "Tests/AccountTests.cs");
    expect(tests).toContain("/api/auth/login");
    expect(tests).toContain("/api/account");
  });

  it("pins every version", async () => {
    // test_every_version_is_pinned
    const files = await windows();
    for (const [path, data] of files) {
      if (path.endsWith(".csproj")) {
        for (const found of iterElements(parseXml(text(data)), "PackageReference")) {
          const version = String(at(found.attrs, "Version") ?? "");
          expect(/^\d+(\.\d+){1,3}$/.test(version), `${path}: ${JSON.stringify(found.attrs)}`).toBe(true);
        }
      }
    }
    const project = parseXml(read(files, "App/App.csproj"));
    expect(findText(project, "PropertyGroup/TargetFramework")).toBe("net10.0-windows10.0.19041.0");
    expect(findText(project, "PropertyGroup/UseWinUI")).toBe("true");
    const tools = at(json(files, ".config/dotnet-tools.json"), "tools");
    const velopack = Object.fromEntries(
      iterElements(project, "PackageReference").map((p) => [
        String(at(p.attrs, "Include")),
        at(p.attrs, "Version"),
      ]),
    );
    expect(at(tools, "vpk", "version")).toBe("1.2.161");
    expect(at(velopack, "Velopack")).toBe("1.2.161");
  });

  it("is downloaded from the website, not from a store", async () => {
    // test_the_app_is_downloaded_from_the_website_not_from_a_store (icon sizes: png-ico.test.ts)
    const files = await windows();
    const project = parseXml(read(files, "App/App.csproj"));
    expect(findText(project, "PropertyGroup/WindowsPackageType")).toBe("None");
    expect(findText(project, "PropertyGroup/WindowsAppSDKSelfContained")).toBe("true");
    expect(findText(project, "PropertyGroup/SelfContained")).toBe("true");
    expect(findText(project, "PropertyGroup/ApplicationIcon")).toBe("App.ico");
    expect(
      [...files.keys()].filter((path) => path.endsWith(".appxmanifest") || path.includes("Store")),
    ).toEqual([]);
    const ico = Buffer.from(fileOf(files, "App/App.ico"));
    expect([ico.readUInt16LE(4), ...[0, 1, 2, 3, 4].map((n) => ico.readUInt8(6 + 16 * n))]).toEqual([
      5, 16, 24, 32, 48, 0,
    ]);
    expect(read(files, "Core/Server.cs")).toContain(
      'Downloads = new("https://tally-notes.apps.forge.test/downloads/windows")',
    );
  });

  it("starts Velopack first and takes updates from the website", async () => {
    // test_velopack_starts_first_and_updates_come_from_the_website
    const files = await windows();
    expect(read(files, "App/App.csproj")).toContain("DISABLE_XAML_GENERATED_MAIN");
    const program = read(files, "App/Program.cs");
    const main = program.slice(program.indexOf("static void Main"));
    expect(program.indexOf("static void Main")).toBeGreaterThanOrEqual(0);
    expect(main.indexOf("VelopackApp.Build().Run();")).toBeGreaterThanOrEqual(0);
    expect(main.indexOf("VelopackApp.Build().Run();")).toBeLessThan(main.indexOf("Application.Start"));
    const updates = read(files, "App/Updates.cs");
    expect(updates).toContain("new(Server.Downloads.ToString())");
    expect(updates).toContain("manager.IsInstalled");
    expect(updates).toContain("ApplyUpdatesAndRestart(found)");
    const window = read(files, "App/MainWindow.xaml.cs");
    expect(window).toContain("updates.CheckAsync()");
    expect(window).toContain("updates.ApplyAsync()");
    expect(read(files, "App/MainWindow.xaml")).toContain('x:Name="UpdateButton"');
    const ignored = read(files, ".gitignore");
    expect(ignored).toContain("publish/");
    expect(ignored).toContain("releases/");
  });

  it("sells a paid app on the website", async () => {
    // test_a_paid_app_sells_on_the_website
    expect(read(await windows(), "Core/Server.cs")).not.toContain("Pricing");
    for (const paid of [await windows("payments"), await windows("payments", "digital_goods")]) {
      expect(read(paid, "Core/Server.cs")).toContain(
        'Pricing = new("https://tally-notes.apps.forge.test/pricing")',
      );
      expect(read(paid, "App/MainWindow.xaml.cs")).toContain("Launcher.LaunchUriAsync(Server.Pricing)");
      expect(read(paid, "Core/Core.csproj")).not.toContain("--exclude-path");
      const all = [...paid.values()].map((data) => Buffer.from(data).toString("utf8")).join("");
      expect(all).not.toContain("StoreContext");
    }
  });

  it("is linked from the website's downloads", async () => {
    // test_the_website_links_the_downloads
    const layout = "web/src/components/Layout.tsx";
    expect(read(await made("tally-notes", ["windows"]), layout)).toContain(
      '<a href="/downloads">Download for Windows</a>',
    );
    expect(read(await made("tally-notes", []), layout)).not.toContain('href="/downloads"');
  });
});
