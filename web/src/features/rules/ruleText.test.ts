import { describe, expect, it } from "vitest";
import {
  sampleLabels,
  sampleMembers,
  sampleProperties,
  sampleStatuses,
  sampleTeams,
  sampleWorkspaceRules,
} from "../../testing/samples";
import { describeAction, describeCondition, describeTrigger, problemText } from "./ruleText";

const lookups = {
  statuses: sampleStatuses,
  labels: sampleLabels,
  properties: sampleProperties,
  members: sampleMembers,
  teams: sampleTeams,
};
const [cancelRule] = sampleWorkspaceRules;
const [, todo, doing, , , done] = sampleStatuses;
const [bug] = sampleLabels;
const [priority, estimate] = sampleProperties;
const [high] = priority.options;
const [hanako] = sampleMembers;
const [frontend] = sampleTeams;
const gone = "00000000-0000-4000-8000-0000000fffff";

describe("既定のルール 3", () => {
  it("トリガーとアクションを文で読める", () => {
    expect(describeTrigger(cancelRule.trigger, lookups)).toBe("ステータスが Cancel(分類)になったとき");
    expect(describeAction(cancelRule.actions[0], lookups)).toBe("子タスクのステータスを Cancel(分類)にする");
  });
});

describe("describeTrigger", () => {
  it("個別のステータスの変更前・変更後を名前で読む", () => {
    expect(
      describeTrigger({ kind: "status_changed", from: { statusId: todo.id }, to: { statusId: doing.id } }, lookups),
    ).toBe("ステータスが ToDo から In Progressになったとき");
    expect(describeTrigger({ kind: "status_changed", from: { statusId: todo.id } }, lookups)).toBe(
      "ステータスが ToDo から変わったとき",
    );
    expect(describeTrigger({ kind: "status_changed" }, lookups)).toBe("ステータスが変わったとき");
  });

  it("更新は見る項目を名前で読み、項目が無ければどの変更でも", () => {
    expect(describeTrigger({ kind: "task_updated", fields: ["due_date", `property:${priority.id}`] }, lookups)).toBe(
      "期限・優先度が変わったとき",
    );
    expect(describeTrigger({ kind: "task_updated", fields: [] }, lookups)).toBe("タスクが更新されたとき");
  });

  it("PR のトリガーを読み、レビューは結果の指定があれば添える", () => {
    expect(describeTrigger({ kind: "pull_request_opened" }, lookups)).toBe("PR が作られたとき");
    expect(describeTrigger({ kind: "pull_request_merged" }, lookups)).toBe("PR がマージされたとき");
    expect(describeTrigger({ kind: "pull_request_closed" }, lookups)).toBe("PR がマージされずに閉じられたとき");
    expect(describeTrigger({ kind: "pull_request_reviewed" }, lookups)).toBe("PR がレビューされたとき");
    expect(describeTrigger({ kind: "pull_request_reviewed", review: "approved" }, lookups)).toBe(
      "PR がレビューされたとき(承認)",
    );
    expect(describeTrigger({ kind: "pull_request_reviewed", review: "changes_requested" }, lookups)).toBe(
      "PR がレビューされたとき(変更の要求)",
    );
  });
});

describe("describeCondition", () => {
  it("ステータスは個別のステータスと分類、等しくないも読める", () => {
    expect(describeCondition({ kind: "status", op: "eq", status: { statusId: done.id } }, lookups)).toBe("ステータスが Done");
    expect(describeCondition({ kind: "status", op: "neq", status: { category: "in_progress" } }, lookups)).toBe(
      "ステータスが In Progress(分類)でない",
    );
  });

  it("紐づいた PR がすべてマージ済み", () => {
    expect(describeCondition({ kind: "all_pull_requests_merged" }, lookups)).toBe("紐づいた PR がすべてマージ済み");
  });

  it("ラベルは含む・含まない", () => {
    expect(describeCondition({ kind: "label", op: "contains", labelId: bug.id }, lookups)).toBe("ラベルに バグを含む");
    expect(describeCondition({ kind: "label", op: "not_contains", labelId: bug.id }, lookups)).toBe(
      "ラベルに バグを含まない",
    );
  });

  it("プロパティは比べ方ごとに読み、選択肢・人は名前を引く", () => {
    expect(describeCondition({ kind: "property", op: "eq", propertyId: priority.id, value: high.id }, lookups)).toBe(
      "優先度が 高",
    );
    expect(describeCondition({ kind: "property", op: "gt", propertyId: estimate.id, value: 3 }, lookups)).toBe(
      "見積もりが 3 より大きい",
    );
    expect(describeCondition({ kind: "property", op: "empty", propertyId: priority.id }, lookups)).toBe("優先度が空");
    expect(describeCondition({ kind: "property", op: "not_empty", propertyId: priority.id }, lookups)).toBe(
      "優先度が空でない",
    );
  });

  it("子タスクかどうか", () => {
    expect(describeCondition({ kind: "is_subtask", subtask: true }, lookups)).toBe("子タスクである");
    expect(describeCondition({ kind: "is_subtask", subtask: false }, lookups)).toBe("子タスクでない");
  });

  it("消えたラベル・プロパティでも投げずに「不明な〜」と読む(壊れたルール)", () => {
    expect(describeCondition({ kind: "label", op: "contains", labelId: gone }, lookups)).toBe("ラベルに 不明なラベルを含む");
    expect(describeCondition({ kind: "property", op: "eq", propertyId: gone, value: "x" }, lookups)).toBe(
      "不明なプロパティが 不明な値",
    );
    // 値の ID や形のある値を、そのまま([object Object] など)出さない
    expect(describeCondition({ kind: "property", op: "contains", propertyId: gone, value: gone }, lookups)).toBe(
      "不明なプロパティに 不明な値を含む",
    );
    expect(
      describeAction({ kind: "set_property", target: "self", propertyId: gone, value: { kind: "user", id: gone } }, lookups),
    ).not.toContain("[object Object]");
  });
});

describe("describeAction", () => {
  it("対象と種類ごとに読む", () => {
    expect(describeAction({ kind: "set_status", target: "self", status: { statusId: done.id } }, lookups)).toBe(
      "ステータスを Doneにする",
    );
    expect(describeAction({ kind: "set_property", target: "self", propertyId: priority.id, value: high.id }, lookups)).toBe(
      "優先度を 高にする",
    );
    expect(describeAction({ kind: "add_label", target: "children", labelId: bug.id }, lookups)).toBe(
      "子タスクのラベルに バグを足す",
    );
    expect(describeAction({ kind: "remove_label", target: "self", labelId: bug.id }, lookups)).toBe("ラベルから バグを外す");
    expect(
      describeAction({ kind: "add_assignee", target: "self", assignee: { kind: "user", id: hanako.principal.id } }, lookups),
    ).toBe("担当者に 佐藤 花子を足す");
    expect(
      describeAction({ kind: "remove_assignee", target: "children", assignee: { kind: "team", id: frontend.id } }, lookups),
    ).toBe("子タスクの担当者から フロントエンドを外す");
    expect(describeAction({ kind: "post_comment", target: "children", body: "確認してください" }, lookups)).toBe(
      "子タスクにコメントを書く",
    );
  });
});

describe("problemText", () => {
  it("壊れている理由を文にする", () => {
    expect(problemText("missing_label")).toBe("使っているラベルが削除されました");
  });
});
