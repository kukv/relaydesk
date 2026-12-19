import type { components } from "../../api/schema.gen";
import type { Team } from "../tasks/view";
import type { Member } from "../workspace/useMembers";

export type Participant = components["schemas"]["ProjectParticipant"];

/** 参加者(人・エージェント・チーム)の表示名。見つからなければ「不明なメンバー」/「不明なチーム」。 */
export function participantName(p: Participant, members: Member[], teams: Team[]): string {
  if (p.kind === "team") {
    return teams.find((t) => t.id === p.id)?.name ?? "不明なチーム";
  }
  return members.find((m) => m.principal.kind === p.kind && m.principal.id === p.id)?.displayName ?? "不明なメンバー";
}

/**
 * 参加者に足せる候補: まだ参加していない人 → エージェント → チーム。ワークスペースの Viewer も参加者にできる(サーバはメンバーかだけを見る。
 * 非公開のプロジェクトを Viewer に見せる手段はこれだけ)。サービスアカウントの参加は自動修正の設定だけで変わるので出さない。
 */
export function participantChoices(current: Participant[], members: Member[], teams: Team[]): Participant[] {
  const joined = (kind: Participant["kind"], id: string) => current.some((p) => p.kind === kind && p.id === id);
  return [
    ...members
      .filter((m) => m.principal.kind === "user" && !m.serviceAccount && !joined("user", m.principal.id))
      .map((m) => ({ kind: "user" as const, id: m.principal.id })),
    ...members
      .filter((m) => m.principal.kind === "agent" && !joined("agent", m.principal.id))
      .map((m) => ({ kind: "agent" as const, id: m.principal.id })),
    ...teams.filter((t) => !joined("team", t.id)).map((t) => ({ kind: "team" as const, id: t.id })),
  ];
}
