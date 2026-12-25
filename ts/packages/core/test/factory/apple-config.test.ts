// The settings of Apple builds (Python: AppleConfig in src/forge/config.py) against the contract of the whole
// config. The contract names no default for `devices` (it comes from a factory), so devices.json has it.
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { z } from "zod";
import { AppleConfig, DEFAULT_DEVICES } from "../../src/factory/index.js";
import { CONTRACTS_DIR, field, type Json, readJson } from "../models/json-shape.js";
import { normalizeSchema, topLevelDefaults } from "../models/schema-normalize.js";
import { type Devices, readApple } from "./apple-golden.js";

describe("AppleConfig", () => {
  const file = join(CONTRACTS_DIR, "schemas", "config", "ForgeConfig.json");
  const contract = field(field(readJson(file), "$defs"), "AppleConfig") ?? null;

  /** The JSON Schema zod writes, in input mode (as pydantic's validation mode). */
  const zodJson = (): Json => z.toJSONSchema(AppleConfig, { io: "input" }) as Json;

  it("accepts what the contract describes", () => {
    expect(normalizeSchema(zodJson())).toEqual(normalizeSchema(contract));
  });

  it("has the contract's defaults", () => {
    const { devices: _devices, ...others } = topLevelDefaults(zodJson());
    expect(others).toEqual(topLevelDefaults(contract));
  });

  it("has Python's defaults in Python's order", () => {
    const { default_devices } = readApple<Devices>("devices.json");
    expect(DEFAULT_DEVICES).toEqual(default_devices);
    const config = AppleConfig.parse({});
    expect(config).toEqual({
      timeout_s: 1800,
      max_screenshots: 40,
      review: false,
      listing: true,
      devices: default_devices,
    });
    expect(Object.keys(config)).toEqual(["timeout_s", "max_screenshots", "review", "listing", "devices"]);
  });

  it("replaces the default devices with given ones and shares them with no other config", () => {
    expect(AppleConfig.parse({ devices: { ios: "iPhone 15" } }).devices).toEqual({ ios: "iPhone 15" });
    const changed = AppleConfig.parse({});
    Object.assign(changed.devices, { ios: "changed" });
    expect(AppleConfig.parse({}).devices).toEqual(DEFAULT_DEVICES);
    expect(DEFAULT_DEVICES.ios).toBe("iPhone 16");
  });

  it.each([{ timeout: 5 }, { timeout_s: "soon" }, { max_screenshots: 1.5 }, { devices: { ios: 16 } }])(
    "refuses %j",
    (config) => {
      expect(AppleConfig.safeParse(config).success).toBe(false);
    },
  );
});
