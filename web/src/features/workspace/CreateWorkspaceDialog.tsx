import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import type { Workspace } from "./useWorkspaces";

function errorMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return "名前か説明が長すぎます。短くしてください";
  }
  if (error instanceof ApiError && error.status === 403) {
    return "ワークスペースを作れるのはシステム管理者だけです";
  }
  return "ワークスペースを作れませんでした。時間をおいてもう一度お試しください";
}

/** ワークスペースを作る(システム管理者)。作ったら一覧を取り直してから onCreated を呼ぶ。 */
export function CreateWorkspaceDialog({
  open,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreated: (workspace: Workspace) => void;
}) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const formId = useId();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const create = useMutation({
    mutationFn: async () => {
      const { data } = await api.POST("/api/workspaces", {
        body: { name: name.trim(), description },
      });
      if (data === undefined) {
        throw new Error("empty response");
      }
      // 行き先の画面が古い一覧で「所属していない」と判断しないよう、取り直し終えてから移る。
      // 一覧を見ている画面が無くても(招待の画面など)キャッシュにあれば取り直す
      await queryClient.invalidateQueries({ queryKey: ["workspaces"], refetchType: "all" });
      return data;
    },
    onSuccess: (workspace) => {
      setName("");
      setDescription("");
      onCreated(workspace);
    },
  });
  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title="ワークスペースを作る"
      footer={
        <>
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            キャンセル
          </Button>
          <Button
            variant="primary"
            type="submit"
            form={formId}
            disabled={name.trim() === ""}
            loading={create.isPending}
          >
            作る
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (name.trim() !== "") create.mutate();
        }}
      >
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
        <TextArea
          label="説明"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          rows={3}
        />
        {create.isError && (
          <p role="alert" className="m-0 text-xs text-danger-ink">
            {errorMessage(create.error)}
          </p>
        )}
      </form>
    </Dialog>
  );
}
