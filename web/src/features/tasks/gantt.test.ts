import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { sampleMilestones, sampleTasks } from "../../testing/samples";
import { barOf, dragResult, ganttRange, ganttRows } from "./gantt";
import type { Milestone, Task } from "./view";

const [task1, task2] = sampleTasks;
const [alpha, beta] = sampleMilestones;

function withDates(startDate?: string, dueDate?: string): Task {
  return { ...task1, startDate, dueDate };
}

describe("ganttRange", () => {
  it("週の目盛りは月曜始まりで、列は 1 週ずつ", () => {
    // 2026-12-01 は火曜、2026-12-20 は日曜
    const r = ganttRange([withDates("2026-12-01", "2026-12-20")], [], "week", "2026-12-12");
    // 1 週の余白をとった前の月曜から、1 週の余白をとった後の日曜まで
    expect(r.start).toBe("2026-11-23");
    expect(r.end).toBe("2026-12-27");
    expect(r.columns.map((c) => c.day)).toEqual(["2026-11-23", "2026-11-30", "2026-12-07", "2026-12-14", "2026-12-21"]);
    expect(r.columns.map((c) => c.label)).toEqual(["11/23", "11/30", "12/7", "12/14", "12/21"]);
  });

  it("日の目盛りは 1 日ずつで、月の初めと最初の列に月を付ける", () => {
    const r = ganttRange([withDates("2026-12-05", "2026-12-06")], [], "day", "2026-12-06");
    expect(r.start).toBe("2026-11-28");
    expect(r.end).toBe("2026-12-13");
    expect(r.columns).toHaveLength(16);
    expect(r.columns.slice(0, 5).map((c) => c.label)).toEqual(["11/28", "29", "30", "12/1", "2"]);
  });

  it("月の目盛りは 1 日始まりで、年をまたぐ月に年を付ける", () => {
    const r = ganttRange([withDates("2026-12-08", "2027-01-15")], [], "month", "2026-12-12");
    expect(r.start).toBe("2026-11-01");
    expect(r.end).toBe("2027-02-28");
    expect(r.columns.map((c) => c.day)).toEqual(["2026-11-01", "2026-12-01", "2027-01-01", "2027-02-01"]);
    expect(r.columns.map((c) => c.label)).toEqual(["2026年11月", "12月", "2027年1月", "2月"]);
  });

  it("minDays より短ければ、始まりはそのままで終わりを目盛りの区切りごとに延ばす", () => {
    // 週: 2026-11-23〜2026-12-27 は 35 日。50 日に足りるまで 1 週ずつ延ばし、日曜で終わる
    const week = ganttRange([withDates("2026-12-01", "2026-12-20")], [], "week", "2026-12-12", 50);
    expect(week.start).toBe("2026-11-23");
    expect(week.end).toBe("2027-01-17");
    expect(week.columns).toHaveLength(8);
    // 日: 16 日 → 20 日
    const day = ganttRange([withDates("2026-12-05", "2026-12-06")], [], "day", "2026-12-06", 20);
    expect(day.start).toBe("2026-11-28");
    expect(day.end).toBe("2026-12-17");
    // 月: 2026-11-01〜2027-02-28(120 日)→ 150 日に足りるまで月末ごとに
    const month = ganttRange([withDates("2026-12-08", "2027-01-15")], [], "month", "2026-12-12", 150);
    expect(month.end).toBe("2027-03-31");
    // 足りていれば変えない
    expect(ganttRange([withDates("2026-12-05", "2026-12-06")], [], "day", "2026-12-06", 10).end).toBe("2026-12-13");
  });

  it("日付が遠くても、日付が無くても今日を含む", () => {
    expect(ganttRange([withDates()], [], "week", "2026-12-12")).toMatchObject({
      start: "2026-11-30",
      end: "2026-12-20",
    });
    const far = ganttRange([withDates("2027-06-01", "2027-06-02")], [], "month", "2026-12-12");
    expect(far.start).toBe("2026-11-01");
    expect(far.end).toBe("2027-07-31");
  });

  it("マイルストーンの期限も範囲に入れる", () => {
    const r = ganttRange([], [beta], "month", "2026-12-12");
    expect(r.end).toBe("2027-02-28");
  });
});

describe("barOf", () => {
  const range = { start: "2026-12-07", end: "2026-12-27", columns: [] };

  it("開始と期限があれば、その間(両端を含む)のバー", () => {
    expect(barOf(withDates("2026-12-08", "2026-12-20"), range, 16)).toEqual({ left: 16, width: 13 * 16, kind: "range" });
  });

  it("片方だけの日付なら 1 日のバー", () => {
    expect(barOf(withDates(undefined, "2026-12-10"), range, 32)).toEqual({ left: 3 * 32, width: 32, kind: "single" });
    expect(barOf(withDates("2026-12-10"), range, 32)).toEqual({ left: 3 * 32, width: 32, kind: "single" });
  });

  it("日付なしは unset", () => {
    expect(barOf(withDates(), range, 32).kind).toBe("unset");
  });
});

describe("dragResult", () => {
  const today = "2026-12-12";

  it("move は開始と期限を同じ日数だけ動かす(月をまたぐ)", () => {
    expect(dragResult(withDates("2026-12-28", "2026-12-31"), "move", 5, today)).toEqual({
      startDate: "2027-01-02",
      dueDate: "2027-01-05",
    });
    expect(dragResult(withDates("2026-12-01", "2026-12-03"), "move", -2, today)).toEqual({
      startDate: "2026-11-29",
      dueDate: "2026-12-01",
    });
  });

  it("end を開始より前へ引くと、開始と同じ日で止まる", () => {
    expect(dragResult(withDates("2026-12-08", "2026-12-20"), "end", -30, today)).toEqual({
      startDate: "2026-12-08",
      dueDate: "2026-12-08",
    });
  });

  it("start を期限より後へ引くと、期限と同じ日で止まる", () => {
    expect(dragResult(withDates("2026-12-08", "2026-12-20"), "start", 30, today)).toEqual({
      startDate: "2026-12-20",
      dueDate: "2026-12-20",
    });
  });

  it("片方だけの日付は、その日を開始と期限の両方として動かす", () => {
    expect(dragResult(withDates(undefined, "2026-12-10"), "end", 3, today)).toEqual({
      startDate: "2026-12-10",
      dueDate: "2026-12-13",
    });
    expect(dragResult(withDates("2026-12-10"), "move", 1, today)).toEqual({
      startDate: "2026-12-11",
      dueDate: "2026-12-11",
    });
  });

  it("set は今日から動かした日数の位置に 1 日の期間を作る", () => {
    expect(dragResult(withDates(), "set", 0, today)).toEqual({ startDate: today, dueDate: today });
    expect(dragResult(withDates(), "set", 20, today)).toEqual({ startDate: "2027-01-01", dueDate: "2027-01-01" });
  });
});

describe("ganttRows", () => {
  const early: Milestone = { ...beta, id: "m-early", name: "早い", dueDate: "2026-12-10" };
  const undated: Milestone = { ...beta, id: "m-undated", name: "期限なし", dueDate: undefined };

  it("マイルストーンの期限順に並べ、期限の無いものは後、最後にマイルストーンなし", () => {
    const rows = ganttRows([task1, task2], [undated, alpha, early]);
    expect(rows.map((r) => r.milestone?.name ?? null)).toEqual(["早い", "α 版", "期限なし", null]);
    expect(rows[1].tasks).toEqual([task2]);
    expect(rows[3].tasks).toEqual([task1]);
  });

  it("マイルストーンなしのタスクが無ければ、その行を出さない", () => {
    expect(ganttRows([task2], [alpha]).map((r) => r.milestone?.id ?? null)).toEqual([alpha.id]);
  });
});

// Review Focus 2: どのタイムゾーンでも日付が動かない
describe.each(["America/Los_Angeles", "Asia/Tokyo"])("%s", (tz) => {
  const original = process.env.TZ;
  beforeAll(() => {
    process.env.TZ = tz;
  });
  afterAll(() => {
    if (original === undefined) delete process.env.TZ;
    else process.env.TZ = original;
  });

  it("週の始まりと日付の移動がずれない", () => {
    expect(ganttRange([withDates("2026-12-20", "2026-12-20")], [], "week", "2026-12-20").start).toBe("2026-12-07");
    expect(dragResult(withDates("2026-12-20", "2026-12-20"), "move", 1, "2026-12-12")).toEqual({
      startDate: "2026-12-21",
      dueDate: "2026-12-21",
    });
    expect(barOf(withDates("2026-12-20"), { start: "2026-12-07", end: "2026-12-27", columns: [] }, 32).left).toBe(13 * 32);
  });
});
