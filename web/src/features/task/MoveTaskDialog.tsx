import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { Picker } from "../../ui/Picker";
import { activeProjects, useProjects } from "../project/useProjects";
import type { Task } from "../tasks/view";

type Props = {
  workspaceId: string;
  task: Task;
  open: boolean;
  onOpenChange: (open: boolean) => void;
};

function moveFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) {
    return "子タスクだけを移すことはできません。親のタスクを移してください";
  }
  if (error instanceof ApiError && error.status === 403) {
    return "移し元か移し先のプロジェクトでタスクを変える権限がありません";
  }
  if (error instanceof ApiError && error.status === 404) {
    return "移し先のプロジェクトが見つかりません。一覧を開き直してください";
  }
  return "タスクを移せませんでした。時間をおいてもう一度試してください";
}

// タスクを別のプロジェクトへ移す(POST /move)。子タスクも一緒に移り、キーは移し先の新しい番号になる。
// 移したタスクを詳細のキャッシュに入れるので、詳細は新しいキーに気づいて URL を置き換える
export function MoveTaskDialog(props: Props) {
  // 開くたびに選択を空から始める(閉じている間は描かない)
  return props.open ? <MoveTaskForm {...props} /> : null;
}

function MoveTaskForm({ workspaceId, task, onOpenChange }: Props) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const [projectId, setProjectId] = useState<string | null>(null);
  // 移し先は自分がタスクを作れる(owner・participant)別のプロジェクト
  const projects = activeProjects(useProjects(workspaceId).data ?? []).filter(
    (p) => p.id !== task.projectId && (p.myRole === "owner" || p.myRole === "participant"),
  );

  const move = useMutation({
    mutationFn: async (to: string) => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/move", {
        params: { path: { workspaceId, taskId: task.id } },
        body: { projectId: to },
      });
      if (data === undefined) throw new Error("empty task response");
      return data;
    },
    onSuccess: async (moved) => {
      queryClient.setQueryData(["task", workspaceId, moved.id], moved);
      queryClient.setQueryData(["task-key", workspaceId, moved.key], moved.id);
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, task.projectId] }),
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, moved.projectId] }),
        queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, moved.id] }),
        queryClient.invalidateQueries({ queryKey: ["my-tasks", workspaceId] }),
      ]);
      onOpenChange(false);
    },
  });

  return (
    <Dialog
      open
      onOpenChange={onOpenChange}
      title="別のプロジェクトへ移す"
      footer={
        <>
          {move.isError && (
            <p role="alert" className="m-0 mr-auto self-center text-xs text-danger-ink">
              {moveFailedMessage(move.error)}
            </p>
          )}
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            キャンセル
          </Button>
          <Button
            variant="primary"
            disabled={projectId === null}
            loading={move.isPending}
            onClick={() => projectId !== null && move.mutate(projectId)}
          >
            移す
          </Button>
        </>
      }
    >
      <div className="flex flex-col gap-2">
        <p className="m-0 text-xs text-ink-sub">
          子タスクも一緒に移り、移し先の新しい番号になります。マイルストーンは外れます。
        </p>
        {projects.length === 0 ? (
          <p className="m-0 text-ink-sub">移せるプロジェクトがありません</p>
        ) : (
          <Picker
            items={projects}
            getKey={(p) => p.id}
            getLabel={(p) => p.name}
            selected={projectId === null ? [] : [projectId]}
            onChange={([id]) => setProjectId(id)}
            placeholder="移し先のプロジェクトを探す…"
          />
        )}
      </div>
    </Dialog>
  );
}
