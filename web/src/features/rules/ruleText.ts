import { propertyText } from "../task/PropertyEditor";
import { assigneeName } from "../tasks/assignees";
import { categories, type Label, type Property, type Status, type Team } from "../tasks/view";
import type { Member } from "../workspace/useMembers";
import type { RuleAction, RuleCondition, RuleProblem, RuleRunOutcome, RuleTrigger, StatusRef } from "./useRules";

// ルールのトリガー・条件・アクションを読める文にする(一覧と編集のダイアログで使う)。
// 壊れたルールは消えた ID を持つので、引けない ID は投げずに「不明な〜」と読む

export type RuleLookups = {
  statuses: Status[];
  labels: Label[];
  properties: Property[];
  members: Member[];
  teams: Team[];
};

// 「キャンセル(分類)」か個別のステータスの名前
function statusRefText(ref: StatusRef, l: RuleLookups): string {
  if (ref.category !== undefined) {
    return `${categories.find((c) => c.key === ref.category)?.label ?? ref.category}(分類)`;
  }
  return l.statuses.find((s) => s.id === ref.statusId)?.name ?? "不明なステータス";
}

const labelName = (id: string | undefined, l: RuleLookups) =>
  l.labels.find((x) => x.id === id)?.name ?? "不明なラベル";

const propertyOf = (id: string | undefined, l: RuleLookups) => l.properties.find((p) => p.id === id);

// 条件・アクションの値。contains の値(選択肢 ID・利用者 ID 1 つ)も複数選択・人の形に包んで名前を引く。
// プロパティが引けなければ値の型も分からないので、ID や形のある値をそのまま出さず「不明な値」と読む
function valueText(property: Property | undefined, value: unknown, l: RuleLookups): string {
  if (property === undefined) return "不明な値";
  const many = property.type === "multi_select" || property.type === "person";
  return propertyText(property, many && !Array.isArray(value) ? [value] : value, l.members);
}

// task_updated の見る項目の名前(ActivityChange.field と同じ名前)。編集のダイアログの選択肢にも使う
export const fieldNames: Record<string, string> = {
  title: "タイトル",
  body: "本文",
  status: "ステータス",
  start_date: "開始日",
  due_date: "期限",
  labels: "ラベル",
  assignees: "担当者",
  milestone: "マイルストーン",
  parent: "親タスク",
};

function fieldName(field: string, l: RuleLookups): string {
  if (field.startsWith("property:")) {
    return propertyOf(field.slice("property:".length), l)?.name ?? "不明なプロパティ";
  }
  return fieldNames[field] ?? field;
}

export function describeTrigger(t: RuleTrigger, l: RuleLookups): string {
  switch (t.kind) {
    case "task_created":
      return "タスクが作成されたとき";
    case "comment_added":
      return "コメントが追加されたとき";
    case "task_updated":
      return t.fields === undefined || t.fields.length === 0
        ? "タスクが更新されたとき"
        : `${t.fields.map((f) => fieldName(f, l)).join("・")}が変わったとき`;
    case "status_changed": {
      const from = t.from === undefined ? undefined : statusRefText(t.from, l);
      const to = t.to === undefined ? undefined : statusRefText(t.to, l);
      if (from !== undefined && to !== undefined) return `ステータスが ${from} から ${to}になったとき`;
      if (to !== undefined) return `ステータスが ${to}になったとき`;
      if (from !== undefined) return `ステータスが ${from} から変わったとき`;
      return "ステータスが変わったとき";
    }
    case "pull_request_opened":
      return "PR が作られたとき";
    case "pull_request_merged":
      return "PR がマージされたとき";
    case "pull_request_closed":
      return "PR がマージされずに閉じられたとき";
    case "pull_request_reviewed":
      return `PR がレビューされたとき${t.review === undefined ? "" : reviewTexts[t.review]}`;
  }
}

const reviewTexts: Record<NonNullable<RuleTrigger["review"]>, string> = {
  approved: "(承認)",
  changes_requested: "(変更の要求)",
};

export function describeCondition(c: RuleCondition, l: RuleLookups): string {
  switch (c.kind) {
    case "status": {
      const name = c.status === undefined ? "不明なステータス" : statusRefText(c.status, l);
      return c.op === "neq" ? `ステータスが ${name}でない` : `ステータスが ${name}`;
    }
    case "label":
      return c.op === "not_contains"
        ? `ラベルに ${labelName(c.labelId, l)}を含まない`
        : `ラベルに ${labelName(c.labelId, l)}を含む`;
    case "is_subtask":
      return c.subtask ? "子タスクである" : "子タスクでない";
    case "all_pull_requests_merged":
      return "紐づいた PR がすべてマージ済み";
    case "property": {
      const property = propertyOf(c.propertyId, l);
      const name = property?.name ?? "不明なプロパティ";
      const value = () => valueText(property, c.value, l);
      const isDate = property?.type === "date";
      switch (c.op) {
        case "empty":
          return `${name}が空`;
        case "not_empty":
          return `${name}が空でない`;
        case "neq":
          return `${name}が ${value()}でない`;
        case "contains":
          return `${name}に ${value()}を含む`;
        case "not_contains":
          return `${name}に ${value()}を含まない`;
        case "gt":
          return `${name}が ${value()} ${isDate ? "より後" : "より大きい"}`;
        case "lt":
          return `${name}が ${value()} ${isDate ? "より前" : "より小さい"}`;
        default:
          return `${name}が ${value()}`;
      }
    }
  }
}

export function describeAction(a: RuleAction, l: RuleLookups): string {
  const of = a.target === "children" ? "子タスクの" : "";
  switch (a.kind) {
    case "set_status":
      return `${of}ステータスを ${a.status === undefined ? "不明なステータス" : statusRefText(a.status, l)}にする`;
    case "set_property": {
      const property = propertyOf(a.propertyId, l);
      return `${of}${property?.name ?? "不明なプロパティ"}を ${valueText(property, a.value, l)}にする`;
    }
    case "add_label":
      return `${of}ラベルに ${labelName(a.labelId, l)}を足す`;
    case "remove_label":
      return `${of}ラベルから ${labelName(a.labelId, l)}を外す`;
    case "add_assignee":
      return `${of}担当者に ${a.assignee ? assigneeName(a.assignee, l.members, l.teams) : "不明な担当者"}を足す`;
    case "remove_assignee":
      return `${of}担当者から ${a.assignee ? assigneeName(a.assignee, l.members, l.teams) : "不明な担当者"}を外す`;
    case "post_comment":
      return a.target === "children" ? "子タスクにコメントを書く" : "コメントを書く";
  }
}

const problemTexts: Record<RuleProblem, string> = {
  missing_status: "使っているステータスが削除されました",
  missing_label: "使っているラベルが削除されました",
  missing_property: "使っているプロパティが削除されたか、アーカイブされました",
  archived_option: "使っている選択肢がアーカイブされました",
  missing_assignee: "使っている人がワークスペースにいません",
};

/** ルールが壊れている理由の文。 */
export function problemText(p: RuleProblem): string {
  return problemTexts[p];
}

const outcomeTexts: Record<RuleRunOutcome, string> = {
  applied: "変更しました",
  no_change: "変更はありませんでした",
  skipped: "このプロジェクトでは使えません",
  broken: "設定が壊れていたため動きませんでした",
  depth_limit: "ルールの連鎖が上限(5 段)に達しました",
  failed: "失敗しました",
};

/** 実行の記録の結果の文。 */
export function outcomeText(o: RuleRunOutcome): string {
  return outcomeTexts[o];
}
