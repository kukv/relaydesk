import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { dueBucket } from "./dueBuckets";

// 期限の文字列と今日の文字列だけで決まり、どのタイムゾーンでも同じになる(dates.test.ts と同じ切り替え方)
const zones = ["America/Los_Angeles", "Asia/Tokyo"];

describe.each(zones)("dueBucket(%s)", (tz) => {
  const original = process.env.TZ;
  beforeAll(() => {
    process.env.TZ = tz;
  });
  afterAll(() => {
    if (original === undefined) delete process.env.TZ;
    else process.env.TZ = original;
  });

  // 2026-12-12 は土曜、2026-12-13 は日曜
  it("昨日は期限切れ、今日は今日", () => {
    expect(dueBucket("2026-12-11", "2026-12-12")).toBe("overdue");
    expect(dueBucket("2025-12-31", "2026-12-12")).toBe("overdue");
    expect(dueBucket("2026-12-12", "2026-12-12")).toBe("today");
  });

  it("今週は今日の翌日から日曜まで", () => {
    // 月曜の今日: 火曜〜日曜が今週、次の月曜はそれ以降
    expect(dueBucket("2026-12-08", "2026-12-07")).toBe("this-week");
    expect(dueBucket("2026-12-13", "2026-12-07")).toBe("this-week");
    expect(dueBucket("2026-12-14", "2026-12-07")).toBe("later");
    // 土曜の今日: 日曜だけが今週
    expect(dueBucket("2026-12-13", "2026-12-12")).toBe("this-week");
    expect(dueBucket("2026-12-14", "2026-12-12")).toBe("later");
  });

  it("日曜の今日に月曜の期限はそれ以降", () => {
    expect(dueBucket("2026-12-14", "2026-12-13")).toBe("later");
  });

  it("年をまたぐ週も日曜まで", () => {
    // 2026-12-31 は木曜、2027-01-03 は日曜
    expect(dueBucket("2027-01-03", "2026-12-31")).toBe("this-week");
    expect(dueBucket("2027-01-04", "2026-12-31")).toBe("later");
  });

  it("期限なしは none", () => {
    expect(dueBucket(null, "2026-12-12")).toBe("none");
  });
});
