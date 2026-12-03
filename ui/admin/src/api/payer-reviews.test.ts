import { describe, expect, it } from "vitest";
import { payerReasonLabel } from "./admin-client";

describe("payerReasonLabel", () => {
  it.each([
    ["profile_name_mismatch", "Payer name differs from profile"],
    ["many_payer_names", "Many payer names"],
    ["shared_payer_contact", "Payer number shared with other profiles"],
    ["shared_payer_name", "Payer name shared with other profiles"],
    ["something_new", "something new"],
  ])("%s → %s", (reason, label) => {
    expect(payerReasonLabel(reason)).toBe(label);
  });
});
