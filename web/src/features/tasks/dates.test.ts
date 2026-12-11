import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { addDays, diffDays, isOverdue, parseDay, todayString } from "./dates";

// Node は実行中に process.env.TZ を変えると、以降の Date のローカル時刻がそのタイムゾーンになる。
// 1 月 1 日の UTC との差(分)で、切り替えが効いていることも確かめる。
const zones = [
  { tz: "America/Los_Angeles", januaryOffset: 480 },
  { tz: "Asia/Tokyo", januaryOffset: -540 },
];

describe.each(zones)("$tz", ({ tz, januaryOffset }) => {
  const original = process.env.TZ;
  beforeAll(() => {
    process.env.TZ = tz;
  });
  afterAll(() => {
    // undefined を代入すると文字列 "undefined" になるので消す
    if (original === undefined) delete process.env.TZ;
    else process.env.TZ = original;
  });

  it("タイムゾーンが切り替わっている", () => {
    expect(new Date(2026, 0, 1).getTimezoneOffset()).toBe(januaryOffset);
  });

  it("parseDay はその日のローカルの正午で、日付がずれない", () => {
    const d = parseDay("2026-12-20");
    expect([d.getFullYear(), d.getMonth(), d.getDate(), d.getHours()]).toEqual([2026, 11, 20, 12]);
  });

  it("todayString はローカルの日付を返す(UTC の日付ではない)", () => {
    // 東京の 12/12 1:00 は UTC では 12/11、ロサンゼルスの 12/12 23:00 は UTC では 12/13
    expect(todayString(new Date(2026, 11, 12, 1, 0))).toBe("2026-12-12");
    expect(todayString(new Date(2026, 11, 12, 23, 0))).toBe("2026-12-12");
  });

  it("addDays は月と年をまたぐ", () => {
    expect(addDays("2026-12-31", 1)).toBe("2027-01-01");
    expect(addDays("2027-03-01", -1)).toBe("2027-02-28");
  });

  it("夏時間の切り替えをまたいでも 1 日ずつ進む", () => {
    // ロサンゼルスの夏時間は 2026-03-08 に始まり 2026-11-01 に終わる
    expect(addDays("2026-03-07", 1)).toBe("2026-03-08");
    expect(addDays("2026-03-08", 1)).toBe("2026-03-09");
    expect(addDays("2026-10-31", 2)).toBe("2026-11-02");
    expect(diffDays("2026-03-01", "2026-03-15")).toBe(14);
    expect(diffDays("2026-11-15", "2026-10-25")).toBe(-21);
  });

  it("isOverdue は期限が今日より前のときだけ真", () => {
    expect(isOverdue("2026-12-11", "2026-12-12")).toBe(true);
    expect(isOverdue("2026-12-12", "2026-12-12")).toBe(false);
    expect(isOverdue("2026-12-13", "2026-12-12")).toBe(false);
    expect(isOverdue(undefined, "2026-12-12")).toBe(false);
    expect(isOverdue(null, "2026-12-12")).toBe(false);
  });
});
