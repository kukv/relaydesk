import { FileText, Pencil } from "lucide-react";
import { useState } from "react";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { Markdown } from "../task/markdown";
import { useProject, useProjectContext, usePutContext } from "./useProject";

type Props = { workspaceId: string; projectId: string };

/** プロジェクトの「コンテキスト」タブ: AI 用の Markdown の文書。編集はオーナーだけ。 */
export function ContextTab({ workspaceId, projectId }: Props) {
  const project = useProject(workspaceId, projectId);
  const context = useProjectContext(workspaceId, projectId);
  const save = usePutContext(workspaceId, projectId);
  // 入力中の文字(null = サーバの値を出す)。取り直しが来ても消さない
  const [draft, setDraft] = useState<string | null>(null);

  if (context.isError && context.data === undefined) {
    return (
      <ErrorState
        message="コンテキストを読み込めませんでした"
        onRetry={() => void context.refetch()}
        retrying={context.isFetching}
      />
    );
  }
  if (context.data === undefined || project.data === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const source = context.data;
  const canEdit = project.data.myRole === "owner";

  return (
    <section aria-label="コンテキスト" className="flex max-w-3xl flex-col gap-3">
      <div className="flex items-start gap-2">
        <p className="m-0 flex-1 text-xs text-ink-sub">
          エージェントがこのプロジェクトで作業するたびに読む文書です。進め方や「小さい作業」の目安などを書きます
        </p>
        {canEdit && draft === null && (
          <IconButton
            size="sm"
            label="コンテキストを編集"
            onClick={() => setDraft(source)}
            icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
          />
        )}
      </div>
      {draft === null ? (
        source.trim() === "" ? (
          <EmptyState
            icon={<FileText aria-hidden="true" className="size-7" strokeWidth={1.6} />}
            title="コンテキストはまだありません"
            description={canEdit ? "編集のボタンから書けます" : "オーナーが書くと、ここに出ます"}
          />
        ) : (
          <div className="rounded-card border border-line bg-surface p-4">
            <Markdown source={source} workspaceId={workspaceId} />
          </div>
        )
      ) : (
        <>
          <TextArea
            label="コンテキスト"
            hideLabel
            autoFocus
            rows={16}
            value={draft}
            onChange={(e) => setDraft(e.target.value)}
            hint="Markdown が使えます(100000 文字まで)"
          />
          <div className="flex justify-end gap-2">
            <Button variant="secondary" size="sm" onClick={() => setDraft(null)}>
              キャンセル
            </Button>
            <Button
              variant="primary"
              size="sm"
              loading={save.isPending}
              onClick={() => {
                if (draft === source) setDraft(null);
                // 保存して取り直した後に表示へ戻す(失敗なら入力を残す。通知は hook)
                else save.mutate(draft, { onSuccess: () => setDraft(null) });
              }}
            >
              保存
            </Button>
          </div>
        </>
      )}
    </section>
  );
}
