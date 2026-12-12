import { assigneeName } from "../tasks/assignees";
import { shortDay, todayString } from "../tasks/dates";
import type { Label, Milestone, Property, Status, Task, Team } from "../tasks/view";
import type { RuleNames } from "../rules/useRules";
import type { Member } from "../workspace/useMembers";
import { propertyText } from "./PropertyEditor";
import type { Activity } from "./useTask";

// 履歴の行の文(「ステータスを「ToDo」から「実装中」に変更」)。行為者は付けない。
// from / to はサーバの JSON のまま(ID か値)なので、引けない ID・知らない項目は名前の無い汎用の文にする

export type ActivityLookups = {
  members: Member[];
  teams: Team[];
  statuses: Status[];
  labels: Label[];
  milestones: Milestone[];
  properties: Property[];
  // 行為者のルールの名前(読み込み中は無い)
  ruleName?: RuleNames;
};

type Change = Activity["changes"][number];
type Assignee = Task["assignees"][number];

const asArray = (v: unknown): unknown[] => (Array.isArray(v) ? v : []);

function isAssignee(v: unknown): v is Assignee {
  return typeof v === "object" && v !== null && "kind" in v && "id" in v;
}

// 配列の値(担当者・ラベル)の増減を「「A」を追加」「「B」を外す」にする
function setDiff(change: Change, keyOf: (v: unknown) => string, nameOf: (v: unknown) => string, what: string): string {
  const from = asArray(change.from);
  const to = asArray(change.to);
  const fromKeys = new Set(from.map(keyOf));
  const toKeys = new Set(to.map(keyOf));
  const added = to.filter((v) => !fromKeys.has(keyOf(v))).map(nameOf);
  const removed = from.filter((v) => !toKeys.has(keyOf(v))).map(nameOf);
  const parts = [
    ...(added.length > 0 ? [`${added.join("、")} を${what}に追加`] : []),
    ...(removed.length > 0 ? [`${removed.join("、")} を${what}から外す`] : []),
  ];
  return parts.length > 0 ? parts.join(" · ") : `${what}を変更`;
}

// 1 つの値の変更(「X を「A」から「B」に変更」・「X を外す」)
function valueChange(what: string, from: string | null, to: string | null): string {
  if (to === null) return `${what}を外す`;
  if (from === null) return `${what}を「${to}」に変更`;
  return `${what}を「${from}」から「${to}」に変更`;
}

const str = (v: unknown): string | null => (typeof v === "string" && v !== "" ? v : null);

// 日付(`YYYY-MM-DD`)は他の画面と同じ短い形にする。文字列から作るのでタイムゾーンでずれない
const day = (v: unknown): string | null => {
  const s = str(v);
  return s === null ? null : shortDay(s, todayString());
};

function changeText(change: Change, ctx: ActivityLookups): string {
  const { field } = change;
  switch (field) {
    case "title":
      return "タイトルを変更";
    case "body":
      return "本文を変更";
    case "status": {
      const name = (v: unknown) =>
        str(v) === null ? null : (ctx.statuses.find((s) => s.id === v)?.name ?? "不明なステータス");
      return valueChange("ステータス", name(change.from), name(change.to));
    }
    case "start_date":
      return valueChange("開始日", day(change.from), day(change.to));
    case "due_date":
      return valueChange("期限", day(change.from), day(change.to));
    case "milestone": {
      const name = (v: unknown) =>
        str(v) === null ? null : (ctx.milestones.find((m) => m.id === v)?.name ?? "不明なマイルストーン");
      return valueChange("マイルストーン", name(change.from), name(change.to));
    }
    case "assignees":
      return setDiff(
        change,
        (v) => (isAssignee(v) ? `${v.kind}:${v.id}` : String(v)),
        (v) => (isAssignee(v) ? assigneeName(v, ctx.members, ctx.teams) : "不明な担当者"),
        "担当者",
      );
    case "labels":
      return setDiff(
        change,
        (v) => String(v),
        (v) => ctx.labels.find((l) => l.id === v)?.name ?? "不明なラベル",
        "ラベル",
      );
    case "parent":
      return "親タスクを変更";
  }
  if (field.startsWith("property:")) {
    const property = ctx.properties.find((p) => p.id === field.slice("property:".length));
    if (property === undefined) return "プロパティを変更";
    const text = (v: unknown) => (v === null || v === undefined ? null : propertyText(property, v, ctx.members));
    return valueChange(`「${property.name}」`, text(change.from), text(change.to));
  }
  return "項目を変更";
}

/** 履歴の 1 行の文(行為者を除く)。 */
export function activityText(activity: Activity, ctx: ActivityLookups): string {
  switch (activity.kind) {
    case "created":
      return "タスクを作成";
    case "moved":
      return "別のプロジェクトへ移動";
    case "relation_added":
      return "関連を追加";
    case "relation_removed":
      return "関連を外す";
    case "pull_request_linked":
      return `PR ${pullRequestName(activity)} を紐づけました`;
    case "pull_request_unlinked":
      return `PR ${pullRequestName(activity)} の紐づけを外しました`;
    case "updated":
      return activity.changes.length === 0 ? "タスクを変更" : activity.changes.map((c) => changeText(c, ctx)).join(" · ");
  }
}

function pullRequestName(activity: Activity): string {
  const pr = activity.pullRequest;
  return pr === undefined ? "" : `${pr.repository}#${pr.number}`;
}
