import { describe, expect, it, vi } from "vitest";
import { sampleActivities, sampleComments, sampleTasks } from "../../testing/samples";
import { lastUpdatedBy, loadOlderComments } from "./useTask";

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

describe("loadOlderComments", () => {
  it("読み足す前の一番古いコメントが見つからないままなら、やり直しは 3 回で止める", async () => {
    // 読むたびに、前の一番古いコメントが無い一覧が返る(消えた・見えなくなった)。続きはいつまでもある
    const fetchNextPage = vi.fn(async () => ({ data: [sampleComments[1]], isError: false, hasNextPage: true }));
    await loadOlderComments({ data: [sampleComments[0]], fetchNextPage } as unknown as Parameters<typeof loadOlderComments>[0]);
    expect(fetchNextPage).toHaveBeenCalledTimes(4);
  });
});
