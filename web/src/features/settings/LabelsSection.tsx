import { Ellipsis, Plus } from "lucide-react";
import { useState } from "react";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { useLabels } from "../tasks/useTasks";
import type { Label } from "../tasks/view";
import { COLOR_CHOICES } from "./ColorChoices";
import { NameColorForm } from "./NameColorForm";
import { useCreateLabel, useDeleteLabel, useUpdateLabel } from "./useSettings";

// 開いている入力: 追加 / 行の編集(同時に 1 つだけ)
type Editing = { kind: "new" } | { kind: "edit"; id: string } | null;

/** ラベル: 作成・名前と色の変更・削除(admin だけ)。並びはサーバの名前順。 */
export function LabelsSection({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useLabels(workspaceId);
  const create = useCreateLabel(workspaceId);
  const update = useUpdateLabel(workspaceId);
  const remove = useDeleteLabel(workspaceId);
  const [editing, setEditing] = useState<Editing>(null);
  const [deleting, setDeleting] = useState<Label | null>(null);
  const labels = query.data;

  let content;
  if (labels === undefined) {
    content = query.isError ? (
      <ErrorState message="ラベルを読み込めませんでした" onRetry={() => void query.refetch()} retrying={query.isFetching} />
    ) : (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (labels.length === 0 && editing === null) {
    content = <p className="m-0 text-xs text-ink-sub">ラベルはまだありません</p>;
  } else {
    content = (
      <RowList label="ラベルの一覧">
        {editing?.kind === "new" && (
          <RowItem>
            <NameColorForm
              nameLabel="ラベル名"
              initialName=""
              initialColor={COLOR_CHOICES[0].value}
              pending={create.isPending}
              onSubmit={(name, color) => create.mutate({ name, color }, { onSuccess: () => setEditing(null) })}
              onCancel={() => setEditing(null)}
            />
          </RowItem>
        )}
        {labels.map((l) => (
          <RowItem key={l.id}>
            {editing?.kind === "edit" && editing.id === l.id ? (
              <NameColorForm
                nameLabel="ラベル名"
                initialName={l.name}
                initialColor={l.color}
                pending={update.isPending}
                onSubmit={(name, color) =>
                  update.mutate({ label: l, name, color }, { onSuccess: () => setEditing(null) })
                }
                onCancel={() => setEditing(null)}
              />
            ) : (
              <>
                <ColorDot color={l.color} />
                <span className="min-w-0 flex-1 truncate">{l.name}</span>
                {canEdit && (
                  <Menu
                    trigger={
                      <IconButton
                        size="sm"
                        label={`${l.name} のメニュー`}
                        icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={2} />}
                      />
                    }
                    items={[
                      { label: "編集", onSelect: () => setEditing({ kind: "edit", id: l.id }) },
                      { label: "削除", danger: true, onSelect: () => setDeleting(l) },
                    ]}
                  />
                )}
              </>
            )}
          </RowItem>
        ))}
      </RowList>
    );
  }

  return (
    <SettingsSection
      title="ラベル"
      description="ワークスペースのすべてのプロジェクトのタスクに付けられます"
      action={
        canEdit && (
          <Button variant="secondary" size="sm" onClick={() => setEditing({ kind: "new" })}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            ラベルを追加
          </Button>
        )
      }
    >
      {content}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="ラベルを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSettled: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">{deleting?.name} を削除します。付いていたタスクからは外れます</p>
      </Dialog>
    </SettingsSection>
  );
}
