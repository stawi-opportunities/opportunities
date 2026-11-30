import { describe, expect, it } from "vitest";
import type { SettingDef, SettingView } from "@/api/admin-client";
import { formatNanos, groupSettings, isDirty, parseGoDuration, validateSetting } from "./settings";

const def = (over: Partial<SettingDef>): SettingDef => ({
  key: "k",
  group: "crawl",
  label: "L",
  description: "",
  type: "int",
  default: "1",
  env: "E",
  consumers: [],
  apply: "live",
  confirm: false,
  ...over,
});

describe("parseGoDuration", () => {
  it.each([
    ["0", 0],
    ["0s", 0],
    ["250ms", 250e6],
    ["90s", 90e9],
    ["1h30m", 5400e9],
    ["1.5h", 5400e9],
    ["-2m", -120e9],
  ])("%s", (raw, ns) => expect(parseGoDuration(raw)).toBe(ns));

  it.each(["", "5", "1d", "h", "1h 30m", "abc"])("rejects %j", (raw) => expect(parseGoDuration(raw)).toBeNull());
});

describe("formatNanos", () => {
  it("drops zero units", () => {
    expect(formatNanos(48 * 3600e9)).toBe("48h");
    expect(formatNanos(90e9)).toBe("1m30s");
    expect(formatNanos(250e6)).toBe("250ms");
    expect(formatNanos(0)).toBe("0s");
  });
});

describe("validateSetting", () => {
  it("int: whole numbers within bounds", () => {
    const d = def({ type: "int", min: "1", max: "200" });
    expect(validateSetting(d, "25")).toBeNull();
    expect(validateSetting(d, " 200 ")).toBeNull();
    expect(validateSetting(d, "0")).toBe("Must be at least 1.");
    expect(validateSetting(d, "201")).toBe("Must be at most 200.");
    expect(validateSetting(d, "2.5")).toBe("Enter a whole number.");
    expect(validateSetting(d, "")).toBe("Enter a value.");
  });

  it("float: numbers within bounds", () => {
    const d = def({ type: "float", min: "0.01", max: "1" });
    expect(validateSetting(d, "0.3")).toBeNull();
    expect(validateSetting(d, "1")).toBeNull();
    expect(validateSetting(d, "0")).toBe("Must be at least 0.01.");
    expect(validateSetting(d, "1.5")).toBe("Must be at most 1.");
    expect(validateSetting(d, "abc")).toBe("Enter a number.");
    expect(validateSetting(d, "NaN")).toBe("Enter a number.");
  });

  it("duration: Go syntax and bounds", () => {
    const d = def({ type: "duration", min: "250ms", max: "60s" });
    expect(validateSetting(d, "1s")).toBeNull();
    expect(validateSetting(d, "60s")).toBeNull();
    expect(validateSetting(d, "100ms")).toBe("Must be at least 250ms.");
    expect(validateSetting(d, "2m")).toBe("Must be at most 60s.");
    expect(validateSetting(d, "1 minute")).toMatch(/duration/);
  });

  it("enum: case-insensitive membership", () => {
    const d = def({ type: "enum", enum: ["enforce", "dry_run", "off"] });
    expect(validateSetting(d, "dry_run")).toBeNull();
    expect(validateSetting(d, "OFF")).toBeNull();
    expect(validateSetting(d, "maybe")).toBe("Choose one of enforce, dry_run, off.");
  });

  it("bool", () => {
    const d = def({ type: "bool" });
    expect(validateSetting(d, "true")).toBeNull();
    expect(validateSetting(d, "nope")).toBe("Enter true or false.");
  });
});

describe("groupSettings and isDirty", () => {
  const view = (key: string, group: string, over: Partial<SettingView> = {}): SettingView => ({
    ...def({ key, group }),
    override: null,
    version: 0,
    ...over,
  });

  it("orders groups as the registry does, unknown groups last", () => {
    const g = groupSettings([view("a", "worker"), view("b", "zzz"), view("c", "how_to_apply"), view("d", "worker")]);
    expect(g.map((x) => x.group)).toEqual(["how_to_apply", "worker", "zzz"]);
    expect(g[1]!.items.map((x) => x.key)).toEqual(["a", "d"]);
  });

  it("compares against the override, else the default", () => {
    expect(isDirty(view("a", "crawl"), "1")).toBe(false);
    expect(isDirty(view("a", "crawl"), "2")).toBe(true);
    expect(isDirty(view("a", "crawl", { override: "5", version: 1 }), "5")).toBe(false);
  });
});
