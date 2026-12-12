import { describe, expect, it } from "vitest";
import { sampleProjectRules, sampleWorkspaceRules } from "../../testing/samples";
import { emptyForm, fromRule, operatorsFor, toInput } from "./ruleForm";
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
