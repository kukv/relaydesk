import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

// コメントのメンション。本文には <@user|team|agent:UUID> のトークンで書く(サーバと同じ形)。
// 候補はメンション候補 API の結果だけを使う(だれをメンションできるかはサーバが決める)

export type MentionCandidates = components["schemas"]["MentionCandidates"];
export type MentionKind = components["schemas"]["MentionKind"];
export type MentionTarget = { kind: MentionKind; id: string };
export type MentionCandidate = MentionTarget & { name: string };

// 半角 @ か全角 ＠(日本語入力のまま打ったもの)から caret までに空白も @ も無い。
// 直前が ASCII の英数字やメールの local part に使う記号(. _ % + -)ならメールアドレスとみなして当たらない。
// 行頭・空白・日本語の文字の直後は当たる(「確認＠た」)
const queryPattern = /(?:^|[^A-Za-z0-9._%+-])[@＠]([^\s@＠]*)$/;

/** caret の前が `@`(全角 `＠` も)+ 空白を含まない文字列なら、その文字列(`@` だけなら空文字)。違えば null。 */
export function mentionQueryAt(text: string, caret: number): string | null {
  const m = queryPattern.exec(text.slice(0, caret));
  return m === null ? null : m[1];
}

/** caret の前の `@query`(全角 `＠` も)を `<@kind:id> ` に置き換え、caret をトークンの後ろ(空白の後)に置く。 */
export function insertMention(
  text: string,
  caret: number,
  query: string,
  target: MentionTarget,
): { text: string; caret: number } {
  const start = Math.min(caret, text.length) - query.length - 1;
  const token = `<@${target.kind}:${target.id}> `;
  return { text: text.slice(0, start) + token + text.slice(caret), caret: start + token.length };
}

/** 候補を 1 列に並べる(API の順のまま、メンバー → チーム)。 */
export function mentionCandidateList(c: MentionCandidates): MentionCandidate[] {
  return [
    ...c.members.map((m) => ({ kind: m.principal.kind, id: m.principal.id, name: m.displayName })),
    ...c.teams.map((t) => ({ kind: "team" as const, id: t.id, name: t.name })),
  ];
}

/** プロジェクトのコメントでメンションできる相手。キー `["mention-candidates", ws, projectId]`。 */
export function useMentionCandidates(workspaceId: string, projectId: string): UseQueryResult<MentionCandidates> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["mention-candidates", workspaceId, projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates", {
        params: { path: { workspaceId, projectId } },
      });
      if (data === undefined) throw new Error("empty mention-candidates response");
      return data;
    },
  });
}
