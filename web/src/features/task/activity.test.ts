import { describe, expect, it } from "vitest";
import { sampleLabels, sampleMembers, sampleMilestones, sampleProperties, sampleStatuses, sampleTeams } from "../../testing/samples";
import { todayString } from "../tasks/dates";
import { activityText } from "./activity";
import type { Activity } from "./useTask";

const lookups = {
  members: sampleMembers,
  teams: sampleTeams,
  statuses: sampleStatuses,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: sampleProperties,
};

const updated = (changes: Activity["changes"]): Activity => ({
  id: "a1",
  kind: "updated",
  actor: { kind: "user", principal: sampleMembers[0].principal },
  changes,
  at: "2026-12-10T08:00:00Z",
});

describe("activityText", () => {
  // 年は実行した日の年から作る(今年なら年を省く)
  const year = Number(todayString().slice(0, 4));

  it("期限・開始日は他の画面と同じ短い形(今年なら M/D)で出す", () => {
    const text = activityText(
      updated([
        { field: "due_date", from: `${year}-12-05`, to: `${year}-12-15` },
        { field: "start_date", from: null, to: `${year}-01-09` },
      ]),
      lookups,
    );
    expect(text).toBe("期限を「12/5」から「12/15」に変更 · 開始日を「1/9」に変更");
  });

  it("今年でない日付は年を付ける", () => {
    const text = activityText(updated([{ field: "due_date", from: `${year - 1}-12-31`, to: null }]), lookups);
    expect(text).toBe("期限を外す");
    expect(activityText(updated([{ field: "due_date", from: null, to: `${year + 1}-01-02` }]), lookups)).toBe(
      `期限を「${year + 1}/1/2」に変更`,
    );
  });

  it("PR の紐づけ・外しはリポジトリと番号で出す", () => {
    const pr = (kind: Activity["kind"]): Activity => ({
      id: "a2",
      kind,
      actor: { kind: "github" },
      changes: [],
      pullRequest: { repository: "o/r", number: 12, url: "https://github.com/o/r/pull/12" },
      at: "2026-12-10T08:00:00Z",
    });
    expect(activityText(pr("pull_request_linked"), lookups)).toBe("PR o/r#12 を紐づけました");
    expect(activityText(pr("pull_request_unlinked"), lookups)).toBe("PR o/r#12 の紐づけを外しました");
  });
});
