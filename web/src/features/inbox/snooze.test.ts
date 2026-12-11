import { describe, expect, it } from "vitest";
import { snoozeChoices } from "./snooze";

// ローカル時刻で作る(どのタイムゾーンで流しても同じ曜日・時刻になる)
const local = (y: number, m: number, d: number, h: number, min = 0) => new Date(y, m - 1, d, h, min);

function untilOf(now: Date, label: string): Date {
  const choice = snoozeChoices(now).find((c) => c.label === label);
  if (choice === undefined) throw new Error(`${label} が無い`);
  return new Date(choice.until);
}

describe("snoozeChoices", () => {
  it("1 時間後 / 明日 9:00 / 来週の月曜 9:00 の 3 つを並べる", () => {
    expect(snoozeChoices(local(2026, 12, 11, 10)).map((c) => c.label)).toEqual([
      "1 時間後",
      "明日 9:00",
      "来週の月曜 9:00",
    ]);
  });

  it("1 時間後はちょうど 60 分後", () => {
    const now = local(2026, 12, 11, 10, 30);
    expect(untilOf(now, "1 時間後").getTime() - now.getTime()).toBe(60 * 60 * 1000);
  });

  it("日曜の 23 時: 明日 9:00 は月曜 9:00、来週の月曜は翌日でなく 8 日後", () => {
    const sunday = local(2026, 12, 13, 23);
    expect(sunday.getDay()).toBe(0);
    expect(untilOf(sunday, "明日 9:00")).toEqual(local(2026, 12, 14, 9));
    expect(untilOf(sunday, "来週の月曜 9:00")).toEqual(local(2026, 12, 21, 9));
  });

  it("金曜の 10 時: 来週の月曜は 3 日後の 9:00", () => {
    const friday = local(2026, 12, 11, 10);
    expect(friday.getDay()).toBe(5);
    expect(untilOf(friday, "来週の月曜 9:00")).toEqual(local(2026, 12, 14, 9));
  });

  it("月曜は 7 日後の月曜、月末は月をまたぐ", () => {
    const monday = local(2026, 11, 30, 8);
    expect(monday.getDay()).toBe(1);
    expect(untilOf(monday, "来週の月曜 9:00")).toEqual(local(2026, 12, 7, 9));
    expect(untilOf(monday, "明日 9:00")).toEqual(local(2026, 12, 1, 9));
  });
});
