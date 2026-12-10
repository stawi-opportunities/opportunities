import { describe, expect, it } from "vitest";
import { accessFromRoles } from "./access";

describe("accessFromRoles", () => {
  it.each([
    [["admin"], "admin"],
    [["owner"], "admin"],
    [["moderator", "admin"], "admin"],
    [["moderator"], "moderator"],
    [["member", "moderator"], "moderator"],
    [["member"], null],
    [[], null],
  ] as const)("%j -> %s", (roles, want) => {
    expect(accessFromRoles([...roles])).toBe(want);
  });
});
