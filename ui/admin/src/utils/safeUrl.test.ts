import { describe, expect, it } from "vitest";
import { safeExternalUrl } from "./safeUrl";

describe("safeExternalUrl", () => {
  it.each(["javascript:alert(1)", " JavaScript:alert(1)", "data:text/html,x", "/relative", "//evil.com", "mailto:a@b.c", "", undefined])(
    "refuses %s",
    (u) => expect(safeExternalUrl(u)).toBe(""),
  );
  it("keeps http(s)", () => {
    expect(safeExternalUrl("https://jobs.example.com/a")).toBe("https://jobs.example.com/a");
    expect(safeExternalUrl("http://example.com")).toBe("http://example.com/");
  });
});
