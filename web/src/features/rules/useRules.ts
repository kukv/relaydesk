import {
  useInfiniteQuery,
  useMutation,
  useQueries,
  useQuery,
  useQueryClient,
  type UseQueryResult,
} from "@tanstack/react-query";
import { ApiError, type Api } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { failedMessage, inIdOrder, useReorder } from "../settings/useSettings";

// 自動化ルールの取得と書き込み。ルールの変更は SSE で配られないので、画面を開いたときと
// 自分の書き込みの後に取り直す(キーは ["rules", ws, ...] で、書き込みの後はまとめて無効化する)

type Schemas = components["schemas"];
export type Rule = Schemas["Rule"];
export type RuleInput = Schemas["RuleInput"];
export type RuleUpdateInput = Schemas["RuleUpdateInput"];
export type RuleTrigger = Schemas["RuleTrigger"];
export type RuleCondition = Schemas["RuleCondition"];
export type RuleAction = Schemas["RuleAction"];
export type RuleProblem = Schemas["RuleProblem"];
export type RuleRun = Schemas["RuleRun"];
export type RuleRunOutcome = Schemas["RuleRunOutcome"];
export type StatusRef = Schemas["StatusRef"];

/**
 * ルールの ID から名前を引く。名前が分かれば名前、消えた・見られない(404)なら null、
 * まだ分からない(読み込み中・失敗)なら undefined。
 */
export type RuleNames = (id: string) => string | null | undefined;

/** 実行の記録を 1 回に取る件数(API の既定と同じ)。これより少なければ続きは無い。 */
export const ruleRunPageSize = 50;

function required<T>(data: T | undefined, what: string): T {
  if (data === undefined) throw new Error(`empty ${what} response`);
  return data;
}

/** ワークスペースの層のルール(並び順)。 */
export function useWorkspaceRules(workspaceId: string): UseQueryResult<Rule[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["rules", workspaceId, "workspace"],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/rules", { params: { path: { workspaceId } } });
      return required(data, "rules");
    },
  });
}

// プロジェクトの層のルールの取得(useProjectRules と useRuleNames が使う)
function projectRulesQuery(api: Api, workspaceId: string, projectId: string) {
  return {
    queryKey: ["rules", workspaceId, "project", projectId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/projects/{projectId}/rules", {
        params: { path: { workspaceId, projectId } },
      });
      return required(data, "project rules");
    },
  };
}

/** プロジェクトの層のルール(並び順)。 */
export function useProjectRules(workspaceId: string, projectId: string): UseQueryResult<Rule[]> {
  const { api } = useApp();
  return useQuery(projectRulesQuery(api, workspaceId, projectId));
}

/** ルールの実行の記録(新しい順)。続きは最後の記録の ID を before に付けて引く。 */
export function useRuleRuns(workspaceId: string, ruleId: string) {
  const { api } = useApp();
  return useInfiniteQuery({
    queryKey: ["rule-runs", workspaceId, ruleId],
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/rules/{ruleId}/runs", {
        params: {
          path: { workspaceId, ruleId },
          query: { limit: ruleRunPageSize, ...(pageParam === undefined ? {} : { before: pageParam }) },
        },
      });
      return required(data, "rule runs");
    },
    getNextPageParam: (last) => (last.length < ruleRunPageSize ? undefined : last[last.length - 1].id),
  });
}

/**
 * ルールの書き込み。成功したらルールの一覧(両方の層)を取り直す。
 * 作成・変更の失敗は呼ぶ側(編集のダイアログ)が文で出すので通知しない。他は通知で伝える。
 */
export function useRuleMutations(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const invalidate = () => queryClient.invalidateQueries({ queryKey: ["rules", workspaceId] });
  const notify = (failed: string) => (error: unknown) =>
    showNotice(failedMessage(error, failed, "画面を開き直してください"));

  const create = useMutation({
    // projectId を渡せばプロジェクトの層、省けばワークスペースの層に作る
    mutationFn: async ({ projectId, body }: { projectId?: string; body: RuleInput }) => {
      const { data } =
        projectId === undefined
          ? await api.POST("/api/workspaces/{workspaceId}/rules", { params: { path: { workspaceId } }, body })
          : await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/rules", {
              params: { path: { workspaceId, projectId } },
              body,
            });
      return required(data, "rule");
    },
    onSuccess: invalidate,
  });

  // 中身の変更は 5 項目すべてを送る(一部だけは 400)
  const update = useMutation({
    mutationFn: async ({ ruleId, body }: { ruleId: string; body: Required<RuleUpdateInput> }) => {
      const { data } = await api.PATCH("/api/workspaces/{workspaceId}/rules/{ruleId}", {
        params: { path: { workspaceId, ruleId } },
        body,
      });
      return required(data, "rule");
    },
    onSuccess: invalidate,
  });

  // enabled だけを送ると、壊れたルールでも中身を検証せずに切り替わる
  const setEnabled = useMutation({
    mutationFn: async ({ ruleId, enabled }: { ruleId: string; enabled: boolean }) => {
      await api.PATCH("/api/workspaces/{workspaceId}/rules/{ruleId}", {
        params: { path: { workspaceId, ruleId } },
        body: { enabled },
      });
    },
    onSuccess: invalidate,
    onError: notify("ルールの有効・無効を切り替えられませんでした"),
  });

  const remove = useMutation({
    mutationFn: async (ruleId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/rules/{ruleId}", { params: { path: { workspaceId, ruleId } } });
    },
    onSuccess: invalidate,
    onError: notify("ルールを削除できませんでした"),
  });

  return { create, update, setEnabled, remove };
}

/**
 * 層のルールの並べ替え(ids は層のルールすべての新しい並び)。projectId を渡せばプロジェクトの層。
 * 一覧を先に並べ替えて見せ、失敗したら戻す。返事を待つ間の並べ替えは、前の返事の後に順に送る。
 */
export function useReorderRules(workspaceId: string, projectId?: string) {
  const { api } = useApp();
  const queryKey = projectId === undefined ? ["rules", workspaceId, "workspace"] : ["rules", workspaceId, "project", projectId];
  return useReorder<Rule>(
    queryKey,
    "ルールを並べ替えられませんでした",
    async (ids) => {
      if (projectId === undefined) {
        await api.PUT("/api/workspaces/{workspaceId}/rules/order", { params: { path: { workspaceId } }, body: { ids } });
      } else {
        await api.PUT("/api/workspaces/{workspaceId}/projects/{projectId}/rules/order", {
          params: { path: { workspaceId, projectId } },
          body: { ids },
        });
      }
    },
    (previous, ids) => inIdOrder(previous, ids, (r) => r.id),
    true,
  );
}

/**
 * 履歴・コメント・通知の行為者のルールの名前を引く関数。ワークスペースの層のルールと、projectId を渡せば
 * そのプロジェクトのルールから引く。ids(表示する行為者のルール)のうち一覧に無いもの(別のプロジェクトの
 * ルール・消えたルール)は 1 つずつ GET /rules/{id} で引き、404 なら null(「削除されたルール」)にする。
 * 読み込み中は undefined を返し、読み込み前に「削除されたルール」と出さない。
 */
export function useRuleNames(workspaceId: string, projectId: string | undefined, ids: string[]): RuleNames {
  const { api } = useApp();
  const workspaceRules = useWorkspaceRules(workspaceId).data;
  const projectRules = useQuery({
    ...projectRulesQuery(api, workspaceId, projectId ?? ""),
    enabled: projectId !== undefined,
  }).data;
  const listed =
    workspaceRules === undefined || (projectId !== undefined && projectRules === undefined)
      ? undefined
      : new Map([...workspaceRules, ...(projectRules ?? [])].map((r) => [r.id, r.name]));
  // 一覧が揃ってから、一覧に無いものだけを引く
  const missing = listed === undefined ? [] : [...new Set(ids)].filter((id) => !listed.has(id));
  const byId = useQueries({
    queries: missing.map((ruleId) => ({
      queryKey: ["rules", workspaceId, "by-id", ruleId],
      queryFn: async (): Promise<string | null> => {
        try {
          const { data } = await api.GET("/api/workspaces/{workspaceId}/rules/{ruleId}", {
            params: { path: { workspaceId, ruleId } },
          });
          return required(data, "rule").name;
        } catch (error) {
          if (error instanceof ApiError && error.status === 404) return null;
          throw error;
        }
      },
    })),
  });
  return (id) => {
    if (listed === undefined) return undefined;
    const name = listed.get(id);
    if (name !== undefined) return name;
    return byId[missing.indexOf(id)]?.data;
  };
}
