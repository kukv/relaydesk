import { describe, expect, it } from "vitest";
import { sampleActivities, sampleTasks } from "../../testing/samples";
import { lastUpdatedBy } from "./useTask";

describe("lastUpdatedBy", () => {
  it("時刻を文字列でなく時刻として比べる(小数の桁が違っても新しい方を選ぶ)", () => {
    const [byHanako, , byIchiro] = sampleActivities;
    const activities = [
      // 文字列で比べると "…10:00:00Z" > "…10:00:00.5Z"(「Z」が「.」より後)になる
      { ...byIchiro, at: "2026-12-11T10:00:00.5Z" },
      { ...byHanako, at: "2026-12-11T10:00:00Z" },
    ];
    expect(lastUpdatedBy(activities, sampleTasks[0])).toBe(byIchiro.actor);
  });
});
