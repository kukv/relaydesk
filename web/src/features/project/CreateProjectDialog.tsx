import { useMutation, useQueryClient } from "@tanstack/react-query";
import { useId, useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { TextField } from "../../ui/TextField";
import type { Project } from "./useProjects";

type Visibility = Project["visibility"];

const visibilities: { value: Visibility; label: string }[] = [
  { value: "public", label: "公開" },
  { value: "private", label: "非公開" },
];

// キーの形はサーバが判定する。400 はサーバの(英語の)文言に直し方を添えて出す
function errorMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return `キーは英大文字で始まる英大文字・数字 2〜10 文字にしてください。名前も入れてください(${error.message})`;
  }
  if (error instanceof ApiError && error.status === 409) {
    return "このキーはすでに使われています。別のキーにしてください";
  }
  if (error instanceof ApiError && error.status === 403) {
    return "プロジェクトを作れるのはワークスペースの管理者とメンバーだけです";
  }
  return "プロジェクトを作れませんでした。時間をおいてもう一度試してください";
}

type Props = {
  workspaceId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // 作った後(サイドメニューの一覧を取り直し終えてから)。画面はそのプロジェクトへ移る
  onCreated: (project: Project) => void;
};

/** プロジェクトを作る(ワークスペースの admin と member)。作った人がオーナーになる。 */
export function CreateProjectDialog(props: Props) {
  // 閉じている間は描かず、開くたびに入力を空にする
  return props.open ? <CreateProjectForm {...props} /> : null;
}

function CreateProjectForm({ workspaceId, onOpenChange, onCreated }: Props) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const formId = useId();
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [visibility, setVisibility] = useState<Visibility>("public");
  const create = useMutation({
    mutationFn: async () => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects", {
        params: { path: { workspaceId } },
        body: { key: key.trim(), name: name.trim(), visibility },
      });
      if (data === undefined) {
        throw new Error("empty response");
      }
      // 移った先の画面とサイドメニューが新しいプロジェクトを持つよう、取り直し終えてから移る
      await queryClient.invalidateQueries({ queryKey: ["projects", workspaceId], refetchType: "all" });
      return data;
    },
    onSuccess: (project) => {
      onOpenChange(false);
      onCreated(project);
    },
  });
  const ready = key.trim() !== "" && name.trim() !== "";
  return (
    <Dialog
      open
      onOpenChange={onOpenChange}
      title="プロジェクトを作る"
      footer={
        <>
          <Button variant="secondary" onClick={() => onOpenChange(false)}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={create.isPending}>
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
          if (ready && !create.isPending) create.mutate();
        }}
      >
        <TextField
          label="キー"
          value={key}
          // キーは英大文字なので、打った小文字は大文字にそろえる(形の判定はサーバ)
          onChange={(e) => setKey(e.target.value.toUpperCase())}
          hint="タスク ID の接頭辞(例 WEB-12 の WEB)。英大文字で始まる英大文字・数字 2〜10 文字。作った後は変えられません"
          autoComplete="off"
          required
        />
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
        <div className="flex flex-col gap-1">
          <span className="text-xs font-medium text-ink">公開範囲</span>
          <SegmentedControl
            label="公開範囲"
            items={visibilities}
            value={visibility}
            onChange={(v) => setVisibility(v as Visibility)}
          />
          <p className="m-0 text-xs text-ink-sub">
            {visibility === "public"
              ? "ワークスペースのメンバー全員が見られます"
              : "参加者(人・チーム)だけが見られます。参加者は作った後に設定で足せます"}
          </p>
        </div>
        {create.isError && (
          <p role="alert" className="m-0 text-xs text-danger-ink">
            {errorMessage(create.error)}
          </p>
        )}
      </form>
    </Dialog>
  );
}
