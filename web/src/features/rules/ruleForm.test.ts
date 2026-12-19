import { describe, expect, it } from "vitest";
import {
  sampleLabels,
  sampleMembers,
  sampleProjectRules,
  sampleProperties,
  sampleServiceAccount,
  sampleStatuses,
  sampleTeams,
  sampleWorkspaceRules,
} from "../../testing/samples";
import {
  actionMissing,
  conditionMissing,
  containsChoices,
  emptyForm,
  fromRule,
  missingFields,
  operatorsFor,
  toInput,
  triggerMissing,
} from "./ruleForm";
import type { Rule } from "./useRules";

// API の Rule から、保存の本文に載る 5 項目だけを取る
const content = (r: Rule) => ({
  name: r.name,
  enabled: r.enabled,
  trigger: r.trigger,
  conditions: r.conditions,
  actions: r.actions,
});

const base: Rule = { ...sampleWorkspaceRules[0], problems: [], canEdit: true };

describe("operatorsFor", () => {
  it("文字は等しい・等しくない・空・空でないだけ", () => {
    expect(operatorsFor("text")).toEqual(["eq", "neq", "empty", "not_empty"]);
  });

  it("数値と日付は大きい・小さいも使える", () => {
    for (const t of ["number", "date"] as const) {
      expect(operatorsFor(t)).toEqual(expect.arrayContaining(["gt", "lt"]));
      expect(operatorsFor(t)).not.toContain("contains");
    }
  });

  it("選択肢と人は含む・含まないも使える", () => {
    for (const t of ["single_select", "multi_select", "person"] as const) {
      expect(operatorsFor(t)).toEqual(expect.arrayContaining(["contains", "not_contains"]));
      expect(operatorsFor(t)).not.toContain("gt");
    }
  });

  it("URL とチェックボックスは等しい・等しくない・空・空でないだけ", () => {
    expect(operatorsFor("url")).toEqual(["eq", "neq", "empty", "not_empty"]);
    expect(operatorsFor("checkbox")).toEqual(["eq", "neq", "empty", "not_empty"]);
  });
});

describe("containsChoices", () => {
  it("人のプロパティの値の候補は利用者だけで、サービスアカウントを除く", () => {
    const person = { ...sampleProperties[0], type: "person" as const, options: [] };
    const lookups = {
      statuses: sampleStatuses,
      labels: sampleLabels,
      properties: [person],
      members: [...sampleMembers, sampleServiceAccount],
      teams: sampleTeams,
    };
    expect(containsChoices(person, lookups).map((c) => c.value)).toEqual(sampleMembers.map((m) => m.principal.id));
  });
});

describe("toInput と fromRule", () => {
  const rules: Rule[] = [
    ...sampleWorkspaceRules,
    ...sampleProjectRules,
    {
      ...base,
      name: "すべての種類",
      enabled: false,
      trigger: {
        kind: "status_changed",
        from: { statusId: "s1" },
        to: { category: "done" },
      },
      conditions: [
        { kind: "status", op: "neq", status: { category: "canceled" } },
        { kind: "label", op: "not_contains", labelId: "l1" },
        { kind: "property", op: "empty", propertyId: "p1" },
        { kind: "property", op: "gt", propertyId: "p2", value: 0 },
        { kind: "property", op: "eq", propertyId: "p3", value: false },
        { kind: "property", op: "contains", propertyId: "p4", value: "o1" },
        { kind: "is_subtask", subtask: false },
      ],
      actions: [
        { kind: "set_status", target: "self", status: { statusId: "s2" } },
        {
          kind: "set_property",
          target: "children",
          propertyId: "p5",
          value: ["u1", "u2"],
        },
        { kind: "add_label", target: "self", labelId: "l1" },
        { kind: "remove_label", target: "children", labelId: "l2" },
        {
          kind: "add_assignee",
          target: "self",
          assignee: { kind: "team", id: "t1" },
        },
        {
          kind: "remove_assignee",
          target: "self",
          assignee: { kind: "user", id: "u1" },
        },
        { kind: "post_comment", target: "children", body: "確認してください" },
      ],
    },
    {
      ...base,
      trigger: { kind: "task_updated", fields: ["labels", "property:p1"] },
    },
    { ...base, trigger: { kind: "comment_added" } },
    {
      ...base,
      name: "変更の要求なら",
      trigger: { kind: "pull_request_reviewed", review: "changes_requested" },
      conditions: [{ kind: "all_pull_requests_merged" }],
    },
    { ...base, name: "どちらでも", trigger: { kind: "pull_request_reviewed" } },
  ];

  it.each(rules.map((r) => [r.name, r] as const))("%s を読み直すと同じ中身になる", (_, r) => {
    expect(toInput(fromRule(r))).toEqual(content(r));
  });

  it("名前の前後の空白を除き、種類に関係の無い値を送らない", () => {
    const form = emptyForm();
    form.name = "  通知する  ";
    form.trigger = {
      kind: "task_created",
      to: { category: "done" },
      fields: ["labels"],
    };
    form.conditions = [
      {
        key: "c",
        value: { kind: "is_subtask", op: "eq", subtask: true, labelId: "l1" },
      },
    ];
    form.actions = [
      {
        key: "a",
        value: {
          kind: "post_comment",
          target: "self",
          body: "x",
          labelId: "l1",
        },
      },
    ];
    expect(toInput(form)).toEqual({
      name: "通知する",
      enabled: true,
      trigger: { kind: "task_created" },
      conditions: [{ kind: "is_subtask", subtask: true }],
      actions: [{ kind: "post_comment", target: "self", body: "x" }],
    });
  });

  it("レビューの結果はレビューのトリガーでだけ送る", () => {
    const form = emptyForm();
    form.trigger = { kind: "pull_request_reviewed", review: "approved" };
    expect(toInput(form).trigger).toEqual({ kind: "pull_request_reviewed", review: "approved" });
    for (const kind of ["pull_request_opened", "pull_request_merged", "pull_request_closed", "task_created"] as const) {
      form.trigger = { kind, review: "approved" };
      expect(toInput(form).trigger).toEqual({ kind });
    }
  });

  it("PR がすべてマージ済みの条件は種類だけを送る", () => {
    const form = emptyForm();
    form.conditions = [{ key: "c", value: { kind: "all_pull_requests_merged", op: "eq", value: "x" } }];
    expect(toInput(form).conditions).toEqual([{ kind: "all_pull_requests_merged" }]);
  });

  it("空・空でないの条件は値を送らない", () => {
    const form = emptyForm();
    form.conditions = [
      {
        key: "c",
        value: {
          kind: "property",
          op: "not_empty",
          propertyId: "p1",
          value: "x",
        },
      },
    ];
    expect(toInput(form).conditions).toEqual([{ kind: "property", op: "not_empty", propertyId: "p1" }]);
  });
});

describe("未入力の項目", () => {
  const lookups = {
    statuses: sampleStatuses,
    labels: sampleLabels,
    properties: sampleProperties,
    members: sampleMembers,
    teams: sampleTeams,
  };
  const [, todo] = sampleStatuses;
  const duplicate = sampleStatuses.find((s) => s.duplicate)!;
  const [bug] = sampleLabels;
  const [priority, estimate] = sampleProperties;
  const [hanako, , viewer] = sampleMembers;
  const [frontend] = sampleTeams;
  const gone = "00000000-0000-4000-8000-0000000fffff";

  describe("トリガー", () => {
    it("どれでも・分類・あるステータスは未入力でない", () => {
      expect(triggerMissing({ kind: "status_changed" }, lookups)).toEqual([]);
      expect(
        triggerMissing({ kind: "status_changed", from: { category: "done" }, to: { statusId: duplicate.id } }, lookups),
      ).toEqual([]);
    });

    it("消えたステータスは選び直す", () => {
      expect(
        triggerMissing({ kind: "status_changed", from: { statusId: gone }, to: { statusId: gone } }, lookups),
      ).toEqual(["from", "to"]);
    });
  });

  describe("条件", () => {
    it.each([
      ["ステータスが無い", { kind: "status", op: "eq" }, ["status"]],
      ["消えたステータス", { kind: "status", op: "eq", status: { statusId: gone } }, ["status"]],
      ["重複扱いのステータスは条件では使える", { kind: "status", op: "eq", status: { statusId: duplicate.id } }, []],
      ["分類", { kind: "status", op: "neq", status: { category: "done" } }, []],
      ["ラベルが無い", { kind: "label", op: "contains" }, ["label"]],
      ["消えたラベル", { kind: "label", op: "contains", labelId: gone }, ["label"]],
      ["ラベル", { kind: "label", op: "contains", labelId: bug.id }, []],
      ["プロパティが無い", { kind: "property", op: "eq" }, ["property"]],
      ["消えたプロパティ", { kind: "property", op: "eq", propertyId: gone, value: 1 }, ["property"]],
      ["値が無い", { kind: "property", op: "gt", propertyId: estimate.id }, ["value"]],
      ["null は値が無い", { kind: "property", op: "eq", propertyId: estimate.id, value: null }, ["value"]],
      ["空の文字はサーバが受けるので値として数える", { kind: "property", op: "eq", propertyId: estimate.id, value: "" }, []],
      ["含むの値が消えた選択肢", { kind: "property", op: "contains", propertyId: priority.id, value: gone }, ["value"]],
      [
        "含むの値がアーカイブした選択肢",
        { kind: "property", op: "not_contains", propertyId: priority.id, value: priority.options[3].id },
        ["value"],
      ],
      ["値を使わない比べ方", { kind: "property", op: "empty", propertyId: estimate.id }, []],
      ["値", { kind: "property", op: "contains", propertyId: priority.id, value: priority.options[0].id }, []],
      ["false(チェックボックスのいいえ)は値として数える", { kind: "property", op: "eq", propertyId: estimate.id, value: false }, []],
      ["子タスクかどうか", { kind: "is_subtask", subtask: false }, []],
      ["PR がすべてマージ済み", { kind: "all_pull_requests_merged" }, []],
    ] as const)("%s", (_, c, want) => {
      expect(conditionMissing(c, lookups)).toEqual(want);
    });
  });

  describe("アクション", () => {
    it.each([
      ["ステータスが無い(新しいルールの最初の行)", { kind: "set_status", target: "self" }, ["status"]],
      ["消えたステータス", { kind: "set_status", target: "self", status: { statusId: gone } }, ["status"]],
      [
        "重複扱いのステータスはアクションでは使えない",
        { kind: "set_status", target: "self", status: { statusId: duplicate.id } },
        ["status"],
      ],
      ["ステータス", { kind: "set_status", target: "self", status: { statusId: todo.id } }, []],
      ["プロパティが無い", { kind: "set_property", target: "self" }, ["property"]],
      ["値が無い", { kind: "set_property", target: "self", propertyId: estimate.id }, ["value"]],
      ["プロパティと値", { kind: "set_property", target: "self", propertyId: estimate.id, value: 3 }, []],
      ["ラベルが無い", { kind: "add_label", target: "self" }, ["label"]],
      ["消えたラベル", { kind: "remove_label", target: "self", labelId: gone }, ["label"]],
      ["ラベル", { kind: "add_label", target: "children", labelId: bug.id }, []],
      ["担当者が無い", { kind: "add_assignee", target: "self" }, ["assignee"]],
      ["割り当てられない人", { kind: "add_assignee", target: "self", assignee: { kind: "user", id: viewer.principal.id } }, ["assignee"]],
      ["人", { kind: "remove_assignee", target: "self", assignee: { kind: "user", id: hanako.principal.id } }, []],
      ["チーム", { kind: "add_assignee", target: "self", assignee: { kind: "team", id: frontend.id } }, []],
      ["本文が無い", { kind: "post_comment", target: "self" }, ["body"]],
      ["空白だけの本文", { kind: "post_comment", target: "self", body: "  " }, ["body"]],
      ["本文", { kind: "post_comment", target: "self", body: "確認してください" }, []],
    ] as const)("%s", (_, a, want) => {
      expect(actionMissing(a, lookups)).toEqual(want);
    });
  });

  it("missingFields は未入力のある行だけを、行のキー(トリガーは trigger)で返す", () => {
    const form = emptyForm();
    form.trigger = { kind: "status_changed", to: { statusId: gone } };
    form.conditions = [
      { key: "c1", value: { kind: "is_subtask", subtask: true } },
      { key: "c2", value: { kind: "label", op: "contains" } },
    ];
    form.actions = [
      { key: "a1", value: { kind: "set_status", target: "self" } },
      { key: "a2", value: { kind: "post_comment", target: "self", body: "x" } },
    ];
    expect(missingFields(form, lookups)).toEqual(
      new Map([
        ["trigger", ["to"]],
        ["c2", ["label"]],
        ["a1", ["status"]],
      ]),
    );
  });

  it("すべて入力済みなら空", () => {
    const form = emptyForm();
    form.actions = [{ key: "a", value: { kind: "set_status", target: "self", status: { category: "done" } } }];
    expect(missingFields(form, lookups).size).toBe(0);
  });
});
