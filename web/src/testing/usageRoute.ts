import type { components } from "../api/schema.gen";

type Report = components["schemas"]["AgentUsageReport"];

/** 今月(2026-12)の使用量。削除したエージェントとその他を含む。 */
export const sampleUsage: Report = {
  month: "2026-12",
  monthlyTokenBudget: 20_000_000,
  total: { tokens: 1_234_567, runs: 21 },
  agents: [
    { agent: { name: "claude", displayName: "Claude" }, spend: { tokens: 900_000, runs: 12 } },
    { agent: { name: "reviewer", displayName: "Reviewer" }, spend: { tokens: 300_000, runs: 8 } },
    { spend: { tokens: 34_567, runs: 1 } },
  ],
  tasks: [
    {
      taskId: "00000000-0000-4000-8000-000000000811",
      key: "RD-11",
      title: "上限の判定を直す",
      spend: { tokens: 1_193_567, runs: 18 },
    },
  ],
  otherTasks: { tokens: 41_000, runs: 3 },
};

const none = { tokens: 0, runs: 0 };

const november: Report = {
  month: "2026-11",
  total: { tokens: 500, runs: 1 },
  agents: [{ agent: { name: "claude", displayName: "Claude" }, spend: { tokens: 500, runs: 1 } }],
  tasks: [],
  otherTasks: { tokens: 500, runs: 1 },
};

/** 使用量の偽の API。12 月(今月)と 11 月だけ使っていて、ほかの月は空。 */
export function usageRoute(init: unknown): { data: Report } {
  const month = (init as { params: { query?: { month?: string } } }).params.query?.month ?? sampleUsage.month;
  const found = [sampleUsage, november].find((r) => r.month === month);
  return { data: found ?? { month, total: none, agents: [], tasks: [], otherTasks: none } };
}
