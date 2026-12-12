import type { components } from "../../api/schema.gen";
import type { Property } from "../tasks/view";
import type { Rule, RuleAction, RuleCondition, RuleInput, RuleTrigger, StatusRef } from "./useRules";

// 編集のダイアログの入力。中身は API の形のまま持ち、条件とアクションの行には並べ替え・削除で崩れないキーを付ける。
// 種類を変えても前の値を残してよい(送るときに toInput がその種類で使う値だけを取る)

export type Operator = components["schemas"]["RuleOperator"];
type PropertyType = Property["type"];

export type RuleRow<T> = { key: string; value: T };

export type RuleForm = {
  name: string;
  // 編集のダイアログでは変えない(今の値を保つ)
  enabled: boolean;
  trigger: RuleTrigger;
  conditions: RuleRow<RuleCondition>[];
  actions: RuleRow<RuleAction>[];
};

let seq = 0;
/** 条件・アクションの行のキー(画面の中でだけ使う)。 */
export function rowKey(): string {
  return `row-${++seq}`;
}

export const newCondition = (): RuleRow<RuleCondition> => ({
  key: rowKey(),
  value: { kind: "status", op: "eq" },
});
export const newAction = (): RuleRow<RuleAction> => ({
  key: rowKey(),
  value: { kind: "set_status", target: "self" },
});

/** 新しいルールの入力: トリガーは作成、アクションは空の行 1 つ(アクションは 1 つ以上要る)。 */
export function emptyForm(): RuleForm {
  return {
    name: "",
    enabled: true,
    trigger: { kind: "task_created" },
    conditions: [],
    actions: [newAction()],
  };
}

export function fromRule(rule: Rule): RuleForm {
  return {
    name: rule.name,
    enabled: rule.enabled,
    trigger: structuredClone(rule.trigger),
    conditions: rule.conditions.map((c) => ({
      key: rowKey(),
      value: structuredClone(c),
    })),
    actions: rule.actions.map((a) => ({
      key: rowKey(),
      value: structuredClone(a),
    })),
  };
}

const always: Operator[] = ["eq", "neq", "empty", "not_empty"];

/** プロパティの型で使える比べ方(設計書 §6.1。サーバの Operator.usableFor と同じ)。 */
export function operatorsFor(type: PropertyType): Operator[] {
  switch (type) {
    case "single_select":
    case "multi_select":
    case "person":
      return [...always, "contains", "not_contains"];
    case "number":
    case "date":
      return [...always, "gt", "lt"];
    default:
      return always;
  }
}

/** 比べ方が値を使うか(空・空でないは使わない)。 */
export const takesValue = (op: Operator | undefined) => op !== "empty" && op !== "not_empty";

// undefined の項目を落とす(送る本文に「無い」と「undefined」を混ぜない)
function defined<T extends object>(o: T): T {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as T;
}

const statusRef = (ref: StatusRef | undefined): StatusRef | undefined =>
  ref === undefined ? undefined : ref.category !== undefined ? { category: ref.category } : { statusId: ref.statusId };

function triggerInput(t: RuleTrigger): RuleTrigger {
  switch (t.kind) {
    case "task_updated":
      return defined({
        kind: t.kind,
        fields: t.fields !== undefined && t.fields.length > 0 ? t.fields : undefined,
      });
    case "status_changed":
      return defined({
        kind: t.kind,
        from: statusRef(t.from),
        to: statusRef(t.to),
      });
    default:
      return { kind: t.kind };
  }
}

function conditionInput(c: RuleCondition): RuleCondition {
  switch (c.kind) {
    case "status":
      return defined({ kind: c.kind, op: c.op, status: statusRef(c.status) });
    case "label":
      return defined({ kind: c.kind, op: c.op, labelId: c.labelId });
    case "property":
      return defined({
        kind: c.kind,
        op: c.op,
        propertyId: c.propertyId,
        value: takesValue(c.op) ? c.value : undefined,
      });
    case "is_subtask":
      return { kind: c.kind, subtask: c.subtask ?? true };
  }
}

function actionInput(a: RuleAction): RuleAction {
  const base = { kind: a.kind, target: a.target };
  switch (a.kind) {
    case "set_status":
      return defined({ ...base, status: statusRef(a.status) });
    case "set_property":
      return defined({ ...base, propertyId: a.propertyId, value: a.value });
    case "add_label":
    case "remove_label":
      return defined({ ...base, labelId: a.labelId });
    case "add_assignee":
    case "remove_assignee":
      return defined({ ...base, assignee: a.assignee });
    case "post_comment":
      return defined({ ...base, body: a.body });
  }
}

/** 送る本文。PATCH は 5 項目すべてが要るので、作成でも変更でも 5 項目を揃える。 */
export function toInput(form: RuleForm): Required<RuleInput> {
  return {
    name: form.name.trim(),
    enabled: form.enabled,
    trigger: triggerInput(form.trigger),
    conditions: form.conditions.map((r) => conditionInput(r.value)),
    actions: form.actions.map((r) => actionInput(r.value)),
  };
}
