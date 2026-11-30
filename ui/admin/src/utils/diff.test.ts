import { describe, expect, it } from "vitest";
import { jsonDiff, showValue } from "./diff";

describe("jsonDiff", () => {
  it("no change, no rows", () => {
    expect(jsonDiff({ a: 1, b: [1, 2] }, { b: [1, 2], a: 1 })).toEqual([]);
  });

  it("a setting update", () => {
    expect(jsonDiff({ value: "hold", version: 1 }, { value: "publish", version: 2 })).toEqual([
      { path: "value", kind: "changed", before: "hold", after: "publish" },
      { path: "version", kind: "changed", before: 1, after: 2 },
    ]);
  });

  it("created resource: every key added", () => {
    expect(jsonDiff(null, { value: "5", version: 1 })).toEqual([
      { path: "value", kind: "added", after: "5" },
      { path: "version", kind: "added", after: 1 },
    ]);
  });

  it("reset: every key removed", () => {
    expect(jsonDiff({ value: "5" }, null)).toEqual([{ path: "value", kind: "removed", before: "5" }]);
  });

  it("nested paths, arrays whole", () => {
    expect(
      jsonDiff(
        { list: { pagination: { delay_ms: 0, max_pages: 10 } }, kinds: ["job"] },
        { list: { pagination: { delay_ms: 500, max_pages: 10 } }, kinds: ["job", "scholarship"] },
      ),
    ).toEqual([
      { path: "kinds", kind: "changed", before: ["job"], after: ["job", "scholarship"] },
      { path: "list.pagination.delay_ms", kind: "changed", before: 0, after: 500 },
    ]);
  });

  it("scalar to object and top-level scalars", () => {
    expect(jsonDiff(3, 4)).toEqual([{ path: "(value)", kind: "changed", before: 3, after: 4 }]);
    expect(jsonDiff("x", { a: 1 })).toEqual([{ path: "(value)", kind: "changed", before: "x", after: { a: 1 } }]);
  });

  it("showValue", () => {
    expect(showValue("a")).toBe("a");
    expect(showValue({ a: 1 })).toBe('{"a":1}');
    expect(showValue(undefined)).toBe("");
  });
});
