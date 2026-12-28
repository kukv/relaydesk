import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import type { TaskRelation, TaskRelationKind } from "./useTask";

// 足せる種類。「ブロックされている」は相手のタスクから見た blocks として足す(API の関連は向きを持たないため)。
// 重複元はステータスも重複扱いに変えるので、関連としては足さない(TaskPage が DuplicateOfDialog で選ばせる)
export type RelationChoice = { label: string; kind: TaskRelationKind; reverse: boolean };
export const relationChoices: RelationChoice[] = [
  { label: "ブロックしている", kind: "blocks", reverse: false },
  { label: "ブロックされている", kind: "blocks", reverse: true },
  { label: "関連", kind: "related", reverse: false },
];

function failedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) return "その関連はすでにあります";
  if (error instanceof ApiError && error.status === 403) return "関連を変える権限がありません";
  if (error instanceof ApiError && error.status === 400) return "このタスクとは関連を付けられません";
  if (error instanceof ApiError && error.status === 404) return "相手のタスクは見られなくなりました";
  return "関連を変えられませんでした。時間をおいてもう一度試してください";
}

/** 関連の追加と外し。 */
export function useRelationMutations(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();

  // 両方のタスクの関連と履歴が変わる
  const invalidate = (otherId: string) =>
    Promise.all(
      [taskId, otherId].flatMap((id) => [
        queryClient.invalidateQueries({ queryKey: ["relations", workspaceId, id] }),
        queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, id] }),
      ]),
    );

  const add = useMutation({
    mutationFn: async ({ choice, otherId }: { choice: RelationChoice; otherId: string }) => {
      const [from, to] = choice.reverse ? [otherId, taskId] : [taskId, otherId];
      await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/relations", {
        params: { path: { workspaceId, taskId: from } },
        body: { targetTaskId: to, kind: choice.kind },
      });
      return otherId;
    },
    onSuccess: invalidate,
    onError: (error) => showNotice(failedMessage(error)),
  });

  const remove = useMutation({
    mutationFn: async (relation: TaskRelation) => {
      await api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}/relations/{relationId}", {
        params: { path: { workspaceId, taskId, relationId: relation.id } },
      });
      return relation.taskId;
    },
    onSuccess: invalidate,
    onError: (error) => showNotice(failedMessage(error)),
  });

  return { add, remove };
}
