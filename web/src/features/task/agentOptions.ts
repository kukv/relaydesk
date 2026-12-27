import { useState } from "react";
import type { components } from "../../api/schema.gen";
import { useAgentReviewSettings, useAgents } from "../settings/useSettings";
import { isActiveRun } from "./agentRunText";
import { useAgentRuns } from "./useAgentRuns";

type AgentModel = components["schemas"]["AgentModel"];
type AgentEffort = components["schemas"]["AgentEffort"];
type AgentRunMode = components["schemas"]["AgentRunMode"];
export type AgentMentionOption = components["schemas"]["AgentMentionOption"];

export const models: AgentModel[] = ["claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5-2"];
export const efforts: AgentEffort[] = ["low", "medium", "high", "xhigh", "max"];
export const modes: AgentRunMode[] = ["edit", "explore", "review"];
export const modeLabels: Record<AgentRunMode, string> = { edit: "Edit", explore: "Explore", review: "レビュー" };

type Values = { model: AgentModel; effort: AgentEffort; mode: AgentRunMode };

// コメントの設定欄の 1 行。locked はそのエージェントの run が待ち・実行中で、値はその run のもの(変えられない)。
// loading は run の一覧かレビュー役の設定をまだ読めていない(実行中かと既定のモードが分からないので変えられない)。
// changed は既定(エージェントの model・effort と、モード edit。自動レビューのレビュー役だけ review)から変えたか
export type AgentOptionRow = { agentId: string; name: string; locked: boolean; loading: boolean; changed: boolean } & Values;

const sameValues = (a: Values, b: Values) => a.model === b.model && a.effort === b.effort && a.mode === b.mode;

/**
 * コメントでメンションしたエージェントの、この依頼だけの設定。mentioned は本文に今あるエージェントのメンション。
 * エージェントの一覧を読めない・エージェントが無効なら行を出さない。送るのは既定から変えた、locked・loading でない行だけ。
 * 選べる行でなくなった(メンションを消した・locked になった)エージェントの選んだ値は捨て、次に選べるときは既定から始める。
 * enabled が false なら(編集の入力欄)エージェントと run を読まない。
 */
export function useAgentOptions(
  workspaceId: string,
  taskId: string,
  mentioned: { id: string; name: string }[],
  enabled: boolean,
) {
  const agents = useAgents(workspaceId, enabled).data;
  const runs = useAgentRuns(workspaceId, taskId, enabled).data;
  // 設定で決めたレビュー役の行だけ、既定のモードが「レビュー」になる。読めなければ(失敗)全員 edit
  const reviewSettings = useAgentReviewSettings(workspaceId, enabled);
  // 選んだ値(エージェントごと)。選んでいなければ既定
  const [chosen, setChosen] = useState<Record<string, Values>>({});

  const rows: AgentOptionRow[] = !enabled || !agents?.enabled
    ? []
    : mentioned.flatMap((m): AgentOptionRow[] => {
        const agent = agents.agents.find((a) => a.id === m.id);
        if (agent === undefined) return [];
        // run の一覧は新しい順。終わっていない run が最新のもの
        const run = runs?.find((r) => r.agentId === m.id && isActiveRun(r));
        if (run !== undefined) {
          const { model, effort, mode } = run;
          return [{ agentId: m.id, name: m.name, model, effort, mode, locked: true, loading: false, changed: false }];
        }
        const mode: AgentRunMode = reviewSettings.data?.reviewerAgentId === m.id ? "review" : "edit";
        const defaults: Values = { model: agent.model, effort: agent.effort, mode };
        if (runs === undefined || reviewSettings.isPending) {
          return [{ agentId: m.id, name: m.name, ...defaults, locked: false, loading: true, changed: false }];
        }
        const values = chosen[m.id] ?? defaults;
        return [
          { agentId: m.id, name: m.name, ...values, locked: false, loading: false, changed: !sameValues(values, defaults) },
        ];
      });
  // 選べる行でなくなったエージェントの選んだ値を捨てる(描き直しの中で 1 度だけ。捨てた後は stale が空になる)
  const stale = Object.keys(chosen).filter((id) => !rows.some((r) => r.agentId === id && !r.locked && !r.loading));
  if (stale.length > 0) {
    setChosen((c) => Object.fromEntries(Object.entries(c).filter(([id]) => !stale.includes(id))));
  }

  return {
    rows,
    onChange: (agentId: string, patch: Partial<Values>) => {
      const row = rows.find((r) => r.agentId === agentId);
      if (row === undefined || row.locked || row.loading) return;
      const { model, effort, mode } = row;
      setChosen((c) => ({ ...c, [agentId]: { model, effort, mode, ...patch } }));
    },
    onReset: (agentId: string) =>
      setChosen((c) => Object.fromEntries(Object.entries(c).filter(([id]) => id !== agentId))),
    toSend: (): AgentMentionOption[] =>
      rows
        .filter((r) => r.changed && !r.locked && !r.loading)
        .map(({ agentId, model, effort, mode }) => ({ agentId, model, effort, mode })),
    reset: () => setChosen({}),
  };
}
