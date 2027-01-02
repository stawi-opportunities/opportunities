import { describe, expect, it } from "vitest";
import { formatSlaAge, outcomeLabel, planStatusLabel } from "./managed";

describe("formatSlaAge", () => {
  it.each([
    [0, "0s"],
    [45, "45s"],
    [150, "2m"],
    [3600, "1h"],
    [3660, "1h 1m"],
    [90000, "1d 1h"],
  ])("%s seconds → %s", (seconds, label) => {
    expect(formatSlaAge(seconds)).toBe(label);
  });

  it("never shows negative ages", () => {
    expect(formatSlaAge(-10)).toBe("0s");
  });
});

describe("managed labels", () => {
  it("maps plan states and outcomes", () => {
    expect(planStatusLabel("paid")).toBe("Active (paid)");
    expect(planStatusLabel("past_due")).toBe("past due");
    expect(outcomeLabel("in_review")).toBe("In review");
    expect(outcomeLabel("something_new")).toBe("something new");
  });
});
