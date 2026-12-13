import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

// コメントのメンション。本文には <@user|team|agent:UUID> のトークンで書く(サーバと同じ形)。
// 候補はメンション候補 API の結果だけを使う(だれをメンションできるかはサーバが決める)

export type MentionCandidates = components["schemas"]["MentionCandidates"];
export type MentionKind = components["schemas"]["MentionKind"];
export type MentionTarget = { kind: MentionKind; id: string };
export type MentionCandidate = MentionTarget & { name: string };

// 半角 @ から caret までに空白も @ も無い(全角 ＠ では開かない)。
// 直前が ASCII の英数字やメールの local part に使う記号(. _ % + -)ならメールアドレスとみなして当たらない。
// 行頭・空白・日本語の文字の直後は当たる(「確認@た」)
const queryPattern = /(?:^|[^A-Za-z0-9._%+-])@([^\s@]*)$/;

/** caret の前が `@` + 空白を含まない文字列なら、その文字列(`@` だけなら空文字)。違えば null。 */
export function mentionQueryAt(text: string, caret: number): string | null {
  const m = queryPattern.exec(text.slice(0, caret));
  return m === null ? null : m[1];
}

const tokenPattern = /<@(user|team|agent):([^>\s]+)>/g;

/** 保存用の本文のトークンを、候補にあるものだけ `@名前` に置き換える。置き換えたものは文中の順で返す。 */
export function toDisplayText(
  source: string,
  candidates: MentionCandidate[],
): { text: string; mentions: MentionCandidate[] } {
  const mentions: MentionCandidate[] = [];
  const text = source.replace(tokenPattern, (token, kind: string, id: string) => {
    const found = candidates.find((c) => c.kind === kind && c.id === id);
    if (found === undefined) return token;
    mentions.push(found);
    return `@${found.name}`;
  });
  return { text, mentions };
}

// text の中の `@名前` のうち mentions に当たるものの位置と、当たった mentions の添字。
// 長い名前から当て、同じ名前は文中の順に mentions の(その名前の)順で割り当てる。数が足りない分は当てない
function findMentions(text: string, mentions: MentionCandidate[]): { start: number; end: number; index: number }[] {
  const queues = new Map<string, number[]>();
  mentions.forEach((m, i) => queues.set(m.name, [...(queues.get(m.name) ?? []), i]));
  const names = [...queues.keys()].sort((a, b) => b.length - a.length);
  const hits: { start: number; end: number; index: number }[] = [];
  let from = 0;
  for (let at = text.indexOf("@", from); at !== -1; at = text.indexOf("@", from)) {
    const name = names.find((n) => (queues.get(n)?.length ?? 0) > 0 && text.startsWith(n, at + 1));
    if (name === undefined) {
      from = at + 1;
      continue;
    }
    const index = queues.get(name)?.shift() as number;
    from = at + 1 + name.length;
    hits.push({ start: at, end: from, index });
  }
  return hits;
}

/** 入力欄の `@名前` を、mentions にあるものだけ保存用のトークンに戻す。 */
export function toSourceText(text: string, mentions: MentionCandidate[]): string {
  let out = "";
  let pos = 0;
  for (const h of findMentions(text, mentions)) {
    const m = mentions[h.index];
    out += `${text.slice(pos, h.start)}<@${m.kind}:${m.id}>`;
    pos = h.end;
  }
  return out + text.slice(pos);
}

/** 入力欄の `@名前` のうちエージェントのメンション(文中の順、重複なし)。 */
export function mentionedAgents(text: string, mentions: MentionCandidate[]): { id: string; name: string }[] {
  const agents: { id: string; name: string }[] = [];
  for (const h of findMentions(text, mentions)) {
    const m = mentions[h.index];
    if (m.kind === "agent" && !agents.some((a) => a.id === m.id)) agents.push({ id: m.id, name: m.name });
  }
  return agents;
}

/**
 * 入力欄の変更に合わせて mentions を直す。前の文字と後の文字で変わった範囲を求め、前の文字の `@名前` のうち
 * その範囲に掛かるもののメンションを外す(消した・名前の中を変えたものは普通の文字になる)。
 * caret(変更後の caret)を渡すと、同じ文字の繰り返しで範囲が決まらないときに caret の位置を変更の場所とする。
 */
export function reconcileMentions(
  oldText: string,
  newText: string,
  mentions: MentionCandidate[],
  caret?: number,
): MentionCandidate[] {
  const maxPrefix = Math.min(oldText.length, newText.length, caret ?? newText.length);
  let prefix = 0;
  while (prefix < maxPrefix && oldText[prefix] === newText[prefix]) prefix++;
  const maxSuffix = Math.min(oldText.length - prefix, newText.length - Math.max(prefix, caret ?? 0));
  let suffix = 0;
  while (suffix < maxSuffix && oldText[oldText.length - 1 - suffix] === newText[newText.length - 1 - suffix]) suffix++;
  const from = prefix;
  const to = oldText.length - suffix;
  const dropped = new Set(
    findMentions(oldText, mentions)
      .filter((h) => from < h.end && to > h.start)
      .map((h) => h.index),
  );
  return dropped.size === 0 ? mentions : mentions.filter((_, i) => !dropped.has(i));
}

/**
 * caret の前の `@query` を `@名前 ` に置き換え、caret を空白の後ろに置く。mentions には文中の位置に合う場所へ差し込む。
 * 置き換える範囲が既存の `@名前` に掛かるとき(名前の途中に caret があるとき)は、そのメンションを外す。
 */
export function insertMention(
  text: string,
  caret: number,
  query: string,
  target: MentionCandidate,
  allMentions: MentionCandidate[],
): { text: string; caret: number; mentions: MentionCandidate[] } {
  const start = Math.min(caret, text.length) - query.length - 1;
  const mentions = reconcileMentions(text, text.slice(0, start) + text.slice(caret), allMentions, start);
  const inserted = `@${target.name} `;
  // 置き換える場所より前にある同じ名前のメンションの数 = 同じ名前の中での順番
  const before = findMentions(text.slice(0, start), mentions).filter(
    (h) => mentions[h.index].name === target.name,
  ).length;
  const sameName = mentions.flatMap((m, i) => (m.name === target.name ? [i] : []));
  const at =
    before < sameName.length
      ? sameName[before]
      : sameName.length > 0
        ? sameName[sameName.length - 1] + 1
        : mentions.length;
  return {
    text: text.slice(0, start) + inserted + text.slice(caret),
    caret: start + inserted.length,
    mentions: [...mentions.slice(0, at), target, ...mentions.slice(at)],
  };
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
