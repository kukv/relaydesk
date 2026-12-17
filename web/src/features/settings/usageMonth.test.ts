import { describe, expect, it } from "vitest";
import { monthLabel, shiftMonth } from "./usageMonth";

describe("usageMonth", () => {
  it("shiftMonth は年をまたいで前後の月にする", () => {
    expect(shiftMonth("2026-12", -1)).toBe("2026-11");
    expect(shiftMonth("2026-01", -1)).toBe("2025-12");
    expect(shiftMonth("2026-12", 1)).toBe("2027-01");
  });

  it("monthLabel は年と月を日本語にする", () => {
    expect(monthLabel("2026-12")).toBe("2026年12月");
    expect(monthLabel("2027-01")).toBe("2027年1月");
  });
});
