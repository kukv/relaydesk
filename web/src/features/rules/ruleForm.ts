import type { components } from "../../api/schema.gen";
import { assigneeChoices } from "../tasks/assignees";
import type { Property } from "../tasks/view";
import type { RuleLookups } from "./ruleText";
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
    case "pull_request_reviewed":
      return defined({ kind: t.kind, review: t.review });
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
    case "all_pull_requests_merged":
      return { kind: c.kind };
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

// ---- 未入力の項目 ----
// 保存の前に、選んでいない・選び直しが要る(消えた・選べない参照先)・空の項目を見つける。サーバの英語の文を出さずに済むよう、
// 画面で入力欄に印を付けて保存を止める

/** 未入力の項目。from・to はトリガーの変更前・変更後。 */
export type MissingField = "from" | "to" | "status" | "label" | "property" | "value" | "assignee" | "body";

/** ステータスの指定が選べるものか。forAction では重複扱いのステータスを選べない。 */
export function statusRefUsable(ref: StatusRef, l: RuleLookups, forAction = false): boolean {
  if (ref.category !== undefined) return true;
  const s = l.statuses.find((x) => x.id === ref.statusId);
  return s !== undefined && !(forAction && s.duplicate);
}

// 値が無いか。false(チェックボックスのいいえ)・0・空の文字・空の配列はサーバが値として受けるので数えない
const blank = (v: unknown) => v === undefined || v === null;

/** 含む・含まないの値に選べるもの(人は利用者でサービスアカウントを除く、選択肢はアーカイブしていないもの)。 */
export function containsChoices(property: Property, l: RuleLookups): { value: string; label: string }[] {
  return property.type === "person"
    ? l.members.filter((m) => m.principal.kind === "user" && !m.serviceAccount).map((m) => ({ value: m.principal.id, label: m.displayName }))
    : property.options.filter((o) => !o.archived).map((o) => ({ value: o.id, label: o.name }));
}

const hasLabel = (id: string | undefined, l: RuleLookups) => id !== undefined && l.labels.some((x) => x.id === id);
const hasProperty = (id: string | undefined, l: RuleLookups) => id !== undefined && l.properties.some((p) => p.id === id);

/** トリガーの未入力。変更前・変更後は省けば「どれでも」なので、消えたステータスだけを数える。 */
export function triggerMissing(t: RuleTrigger, l: RuleLookups): MissingField[] {
  if (t.kind !== "status_changed") return [];
  const out: MissingField[] = [];
  if (t.from !== undefined && !statusRefUsable(t.from, l)) out.push("from");
  if (t.to !== undefined && !statusRefUsable(t.to, l)) out.push("to");
  return out;
}

export function conditionMissing(c: RuleCondition, l: RuleLookups): MissingField[] {
  switch (c.kind) {
    case "status":
      return c.status === undefined || !statusRefUsable(c.status, l) ? ["status"] : [];
    case "label":
      return hasLabel(c.labelId, l) ? [] : ["label"];
    case "property": {
      const property = l.properties.find((p) => p.id === c.propertyId);
      if (property === undefined) return ["property"];
      if (!takesValue(c.op)) return [];
      // 含む・含まないの値は選択肢から選ぶので、消えた・アーカイブした値も選び直す
      if (c.op === "contains" || c.op === "not_contains") {
        return containsChoices(property, l).some((o) => o.value === c.value) ? [] : ["value"];
      }
      return blank(c.value) ? ["value"] : [];
    }
    case "is_subtask":
    case "all_pull_requests_merged":
      return [];
  }
}

export function actionMissing(a: RuleAction, l: RuleLookups): MissingField[] {
  switch (a.kind) {
    case "set_status":
      return a.status === undefined || !statusRefUsable(a.status, l, true) ? ["status"] : [];
    case "set_property":
      if (!hasProperty(a.propertyId, l)) return ["property"];
      return blank(a.value) ? ["value"] : [];
    case "add_label":
    case "remove_label":
      return hasLabel(a.labelId, l) ? [] : ["label"];
    case "add_assignee":
    case "remove_assignee": {
      const id = a.assignee?.id;
      return assigneeChoices(l.members, l.teams).some((c) => c.key === id) ? [] : ["assignee"];
    }
    case "post_comment":
      return (a.body ?? "").trim() === "" ? ["body"] : [];
  }
}

/** 未入力のある行の、行のキー(トリガーは "trigger")→ 未入力の項目。空なら保存できる。 */
export function missingFields(form: RuleForm, l: RuleLookups): Map<string, MissingField[]> {
  const out = new Map<string, MissingField[]>();
  const add = (key: string, fields: MissingField[]) => {
    if (fields.length > 0) out.set(key, fields);
  };
  add("trigger", triggerMissing(form.trigger, l));
  for (const r of form.conditions) add(r.key, conditionMissing(r.value, l));
  for (const r of form.actions) add(r.key, actionMissing(r.value, l));
  return out;
}
