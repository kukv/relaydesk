import type { Member } from "../workspace/useMembers";
import type { Task, Team } from "./view";

type Assignee = Task["assignees"][number];

export type AssigneeChoice = { key: string; kind: Assignee["kind"]; label: string };

/**
 * 担当者の候補(人・エージェント → チーム)。Viewer は割り当てられないので出さない(親 §7)。サービスアカウント(自動化の
 * run の依頼者)も担当者にしないので出さない。
 */
export function assigneeChoices(members: Member[], teams: Team[]): AssigneeChoice[] {
  return [
    ...members
      .filter((m) => m.role !== "viewer" && !m.serviceAccount)
      .map((m) => ({ key: m.principal.id, kind: m.principal.kind, label: m.displayName })),
    ...teams.map((t) => ({ key: t.id, kind: "team" as const, label: t.name })),
  ];
}

/** 担当者の表示名。メンバー・チームに見つからなければ「不明な担当者」。 */
export function assigneeName(a: Assignee, members: Member[], teams: Team[]): string {
  if (a.kind === "team") return teams.find((t) => t.id === a.id)?.name ?? "不明な担当者";
  return members.find((m) => m.principal.id === a.id)?.displayName ?? "不明な担当者";
}

/** Picker で選んだキーを担当者の全体にする(API は全体で置き換える)。今の担当者は候補に無くても残す。 */
export function toAssignees(keys: string[], choices: AssigneeChoice[], current: Assignee[] = []): Assignee[] {
  return keys.flatMap((key) => {
    const choice = choices.find((c) => c.key === key);
    if (choice) return [{ kind: choice.kind, id: key }];
    const kept = current.find((a) => a.id === key);
    return kept ? [kept] : [];
  });
}
