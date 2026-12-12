import { ApiError } from "../api/client";
import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleProjectRules, sampleRuleRuns, sampleWorkspaceRules } from "./samples";

type Schemas = components["schemas"];

type Init = {
  params: { path: Record<string, string>; query?: { before?: string; limit?: number } };
  body?: unknown;
};

// 自動化ルールの偽の API。ワークスペースの層・プロジェクトの層の一覧と作成、有効の切り替え・中身の変更(PATCH)、
// 並べ替え、削除、実行の記録(before で続きを引く)。書き込みは state を変えるので、取り直すと結果が出る。
// プロジェクトの層は、どのプロジェクトの ID で引いても同じ一覧を返す
export function ruleRoutes(
  opts: {
    workspaceRules?: Schemas["Rule"][];
    projectRules?: Schemas["Rule"][];
    runs?: Schemas["RuleRun"][];
    // 見ている人が変えられるか(API の rule.canEdit)。ワークスペースの層は admin、プロジェクトの層はオーナー
    canEditWorkspace?: boolean;
    canEditProject?: boolean;
  } = {},
): FakeRoutes {
  const state = {
    workspaceRules: structuredClone(opts.workspaceRules ?? sampleWorkspaceRules).map((r) =>
      opts.canEditWorkspace === undefined ? r : { ...r, canEdit: opts.canEditWorkspace },
    ),
    projectRules: structuredClone(opts.projectRules ?? sampleProjectRules).map((r) =>
      opts.canEditProject === undefined ? r : { ...r, canEdit: opts.canEditProject },
    ),
    runs: [...(opts.runs ?? sampleRuleRuns)],
  };
  const all = () => [...state.workspaceRules, ...state.projectRules];
  const find = (init: unknown) => {
    const rule = all().find((r) => r.id === (init as Init).params.path.ruleId);
    if (rule === undefined) throw new ApiError(404, "not_found", "rule not found");
    return rule;
  };
  let seq = 0;
  // 作ったルールは層の末尾に足す(壊れているかは見ない)
  const create = (rules: Schemas["Rule"][], init: unknown, canEdit: boolean, projectId?: string) => {
    const input = (init as Init).body as Schemas["RuleInput"];
    const created: Schemas["Rule"] = {
      id: `rule-${++seq}`,
      ...(projectId === undefined ? {} : { projectId }),
      name: input.name,
      enabled: input.enabled ?? true,
      position: rules.length,
      trigger: input.trigger,
      conditions: input.conditions ?? [],
      actions: input.actions,
      problems: [],
      canEdit,
    };
    rules.push(created);
    return { data: created };
  };
  const reorder = (rules: Schemas["Rule"][], ids: string[]) =>
    ids.flatMap((id, position) => rules.filter((r) => r.id === id).map((r) => ({ ...r, position })));

  return {
    GET: {
      "/api/workspaces/{workspaceId}/rules": () => ({ data: state.workspaceRules }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/rules": () => ({ data: state.projectRules }),
      "/api/workspaces/{workspaceId}/rules/{ruleId}": (init) => ({ data: find(init) }),
      "/api/workspaces/{workspaceId}/rules/{ruleId}/runs": (init) => {
        const { path, query } = (init as Init).params;
        const runs = state.runs.filter((r) => r.ruleId === path.ruleId);
        const from = query?.before === undefined ? 0 : runs.findIndex((r) => r.id === query.before) + 1;
        return { data: runs.slice(from, from + (query?.limit ?? 50)) };
      },
    },
    POST: {
      "/api/workspaces/{workspaceId}/rules": (init) => create(state.workspaceRules, init, opts.canEditWorkspace ?? true),
      "/api/workspaces/{workspaceId}/projects/{projectId}/rules": (init) =>
        create(state.projectRules, init, opts.canEditProject ?? true, (init as Init).params.path.projectId),
    },
    PATCH: {
      "/api/workspaces/{workspaceId}/rules/{ruleId}": (init) => {
        const rule = find(init);
        Object.assign(rule, (init as Init).body);
        return { data: rule };
      },
    },
    PUT: {
      "/api/workspaces/{workspaceId}/rules/order": (init) => {
        state.workspaceRules = reorder(state.workspaceRules, ((init as Init).body as Schemas["RuleIDs"]).ids);
        return { data: state.workspaceRules };
      },
      "/api/workspaces/{workspaceId}/projects/{projectId}/rules/order": (init) => {
        state.projectRules = reorder(state.projectRules, ((init as Init).body as Schemas["RuleIDs"]).ids);
        return { data: state.projectRules };
      },
    },
    DELETE: {
      "/api/workspaces/{workspaceId}/rules/{ruleId}": (init) => {
        const { ruleId } = (init as Init).params.path;
        state.workspaceRules = state.workspaceRules.filter((r) => r.id !== ruleId);
        state.projectRules = state.projectRules.filter((r) => r.id !== ruleId);
        return {};
      },
    },
  };
}
