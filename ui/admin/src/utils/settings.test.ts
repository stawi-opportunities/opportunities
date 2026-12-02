import { describe, expect, it } from "vitest";
import type { SettingDef, SettingView } from "@/api/admin-client";
import {
  confirmWhenHint,
  disagreement,
  formatNanos,
  isSafetyKnob,
  groupSettings,
  isDirty,
  parseGoDuration,
  pendingRestart,
  reportedValues,
  resetExplanation,
  sameSettingValue,
  serverConfirmMessage,
  validateSetting,
} from "./settings";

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

describe("sameSettingValue", () => {
  it.each([
    ["duration", "48h", "48h0m0s", true],
    ["duration", "90s", "1m30s", true],
    ["duration", "1s", "2s", false],
    ["int", "4", "04", true],
    ["int", "2", "4", false],
    ["float", "0.3", "0.30", true],
    ["bool", "TRUE", "t", true],
    ["bool", "true", "false", false],
    ["enum", "Hold", "hold", true],
  ] as const)("%s %s vs %s", (type, a, b, want) => expect(sameSettingValue({ type }, a, b)).toBe(want));
});

describe("pendingRestart", () => {
  const view = (over: Partial<SettingView>): SettingView => ({
    ...def({ apply: "restart", default: "2" }),
    override: "4",
    version: 1,
    effective: { crawler: { value: "2", reported_at: "2026-11-30T09:00:00Z", stale: false } },
    ...over,
  });

  it("names the override a restart has not picked up", () => expect(pendingRestart(view({}))).toBe("4"));
  it("is null once every consumer runs with it", () =>
    expect(pendingRestart(view({ effective: { crawler: { value: "4", reported_at: "", stale: false } } }))).toBeNull());
  it("is null for a live setting", () => expect(pendingRestart(view({ apply: "live" }))).toBeNull());
  it("is null without an override", () => expect(pendingRestart(view({ override: null }))).toBeNull());
  it("is null with nothing reported", () => expect(pendingRestart(view({ effective: {} }))).toBeNull());
  it("flags a consumer still on the old value", () =>
    expect(
      pendingRestart(
        view({
          effective: {
            crawler: { value: "4", reported_at: "", stale: false },
            worker: { value: "2", reported_at: "", stale: false },
          },
        }),
      ),
    ).toBe("4"));
  it("flags a pod still on the old value while its peers run the override", () =>
    expect(
      pendingRestart(
        view({
          effective: {
            crawler: { value: "4", values: ["2", "4"], instances: 3, disagree: true, reported_at: "", stale: false },
          },
        }),
      ),
    ).toBe("4"));
  it("is null when every pod runs the override", () =>
    expect(
      pendingRestart(
        view({ effective: { crawler: { value: "4", values: ["4"], instances: 3, disagree: false, reported_at: "", stale: false } } }),
      ),
    ).toBeNull());
});

describe("reportedValues", () => {
  it("uses the distinct values when present", () =>
    expect(reportedValues({ value: "2", values: ["2", "4"], reported_at: "", stale: false })).toEqual(["2", "4"]));
  it("falls back to the one value (older server, or an empty list)", () => {
    expect(reportedValues({ value: "2", reported_at: "", stale: false })).toEqual(["2"]);
    expect(reportedValues({ value: "2", values: [], reported_at: "", stale: false })).toEqual(["2"]);
  });
});

describe("disagreement", () => {
  it("names the component and the values its pods report", () =>
    expect(
      disagreement("crawler", { value: "4", values: ["2", "4"], instances: 2, disagree: true, reported_at: "", stale: false }),
    ).toBe("crawler pods disagree: 2, 4 — a rollout may be in progress"));
  it("is null when the pods agree", () =>
    expect(disagreement("crawler", { value: "4", values: ["4"], instances: 3, disagree: false, reported_at: "", stale: false })).toBeNull());
  it("is null for a report without the field", () =>
    expect(disagreement("worker", { value: "4", reported_at: "", stale: false })).toBeNull());
});

describe("confirmWhenHint", () => {
  it.each([
    ["below the default", "0.6", "Asks for confirmation when set below the default (0.6)."],
    ["above the default", "0.3", "Asks for confirmation when set above the default (0.3)."],
    ["0 (no limit)", "500", "Asks for confirmation when set to 0 (no limit)."],
  ])("%s", (when, dflt, want) => expect(confirmWhenHint({ confirm_when: when, default: dflt })).toBe(want));
  it("is null without a rule", () => expect(confirmWhenHint({ default: "1" })).toBeNull());
});

describe("isSafetyKnob", () => {
  it("is a bulk switch or a knob with a confirm rule", () => {
    expect(isSafetyKnob({ confirm: true })).toBe(true);
    expect(isSafetyKnob({ confirm: false, confirm_when: "above the default" })).toBe(true);
    expect(isSafetyKnob({ confirm: false })).toBe(false);
    expect(isSafetyKnob({ confirm: false, confirm_when: "" })).toBe(false);
  });
});

describe("resetExplanation", () => {
  it("names the env var and the default", () => {
    const s: SettingView = { ...def({ env: "CRAWL_X", default: "25" }), override: "40", version: 2 };
    expect(resetExplanation(s)).toBe(
      "The override (40) is removed. After the reset the deploy env value of CRAWL_X applies, or the default 25; the api cannot see the env value.",
    );
  });
});

describe("serverConfirmMessage", () => {
  it("drops the API instruction", () =>
    expect(serverConfirmMessage("raising the breaker above its default loosens it; resend with confirm=true")).toBe(
      "Raising the breaker above its default loosens it.",
    ));
  it("reads the server's breaker message", () =>
    expect(
      serverConfirmMessage(
        "this value loosens Breaker: largest share hidden beyond its default (0.3); resend with confirm=true",
      ),
    ).toBe("This value loosens Breaker: largest share hidden beyond its default (0.3)."));
  it("reads the server's bulk-switch message", () =>
    expect(serverConfirmMessage("this switch can hide or expose listings in bulk; resend with confirm=true")).toBe(
      "This switch can hide or expose listings in bulk.",
    ));
  it("falls back when nothing is left", () =>
    expect(serverConfirmMessage("resend with confirm=true")).toBe("The server asks you to confirm this change."));
});
