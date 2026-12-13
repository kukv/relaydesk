import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleAgents } from "./samples";

type Schemas = components["schemas"];

type Init = { params: { path: Record<string, string> }; body?: Record<string, unknown> };

/**
 * エージェントの偽の API。enabled が false なら無効(一覧は空)。
 * 作成・変更・削除は state.agents を変え、次の読み込みに出る。
 */
export function agentRoutes(
  opts: { enabled?: boolean; canManage?: boolean; agents?: Schemas["Agent"][] } = {},
) {
  const enabled = opts.enabled ?? true;
  const state = {
    agents: structuredClone(opts.agents ?? sampleAgents),
    settings: { runTokenLimit: 1_000_000, maxConcurrentRuns: 2, monthlyTokenBudget: 20_000_000, monthlyTokenUsage: 1_234_567 },
  };
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/agent-settings": () => ({
        data: { ...state.settings, canManage: opts.canManage ?? true },
      }),
      "/api/workspaces/{workspaceId}/agents": () => ({
        data: { enabled, canManage: enabled && (opts.canManage ?? true), agents: enabled ? state.agents : [] },
      }),
    },
    PUT: {
      "/api/workspaces/{workspaceId}/agent-settings": (init) => {
        const body = (init as Init).body ?? {};
        state.settings = {
          ...state.settings,
          runTokenLimit: Number(body.runTokenLimit),
          maxConcurrentRuns: Number(body.maxConcurrentRuns),
          monthlyTokenBudget: Number(body.monthlyTokenBudget),
        };
        return { data: { ...state.settings, canManage: true } };
      },
    },
    POST: {
      "/api/workspaces/{workspaceId}/agents": (init) => {
        const body = (init as Init).body ?? {};
        const created: Schemas["Agent"] = {
          id: `agent-${state.agents.length + 1}`,
          name: String(body.name),
          displayName: String(body.displayName),
          model: (body.model as Schemas["AgentModel"] | undefined) ?? "claude-opus-5-5",
          effort: (body.effort as Schemas["AgentEffort"] | undefined) ?? "high",
          instructions: String(body.instructions ?? ""),
          createdAt: "2026-12-13T09:00:00Z",
        };
        state.agents.push(created);
        return { data: created };
      },
    },
    PATCH: {
      "/api/workspaces/{workspaceId}/agents/{agentId}": (init) => {
        const { params, body = {} } = init as Init;
        const agent = state.agents.find((a) => a.id === params.path.agentId)!;
        if (typeof body.displayName === "string") agent.displayName = body.displayName;
        if (body.model !== undefined) agent.model = body.model as Schemas["AgentModel"];
        if (typeof body.instructions === "string") agent.instructions = body.instructions;
        return { data: agent };
      },
    },
    DELETE: {
      "/api/workspaces/{workspaceId}/agents/{agentId}": (init) => {
        state.agents = state.agents.filter((a) => a.id !== (init as Init).params.path.agentId);
        return {};
      },
    },
  };
  return { routes, state };
}
