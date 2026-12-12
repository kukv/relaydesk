import { SortableContext, verticalListSortingStrategy } from "@dnd-kit/sortable";
import { Copy, Ellipsis, Plus } from "lucide-react";
import { useState } from "react";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { StatusIcon } from "../../ui/StatusIcon";
import { useStatuses } from "../tasks/useTasks";
import { categories, type Status, type StatusCategory } from "../tasks/view";
import { COLOR_CHOICES } from "./ColorChoices";
import { NameColorForm } from "./NameColorForm";
import { SortableArea, SortableRow } from "./Sortable";
import {
  statusDropOrder,
  useCreateStatus,
  useDeleteStatus,
  useReorderStatuses,
  useUpdateStatus,
} from "./useSettings";

// 開いている入力: 分類に足す / 行を編集する(同時に 1 つだけ)
type Editing = { kind: "new"; category: StatusCategory } | { kind: "edit"; id: string } | null;

/** ステータス: 分類(5 つで固定)ごとに並べる。並べ替えは同じ分類の中だけ。 */
export function StatusesSection({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useStatuses(workspaceId);
  const create = useCreateStatus(workspaceId);
  const update = useUpdateStatus(workspaceId);
  const remove = useDeleteStatus(workspaceId);
  const reorder = useReorderStatuses(workspaceId);
  const [editing, setEditing] = useState<Editing>(null);
  const [deleting, setDeleting] = useState<Status | null>(null);
  const statuses = query.data;

  let content;
  if (statuses === undefined) {
    content = query.isError ? (
      <ErrorState
        message="ステータスを読み込めませんでした"
        onRetry={() => void query.refetch()}
        retrying={query.isFetching}
      />
    ) : (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else {
    // 送っている間もつまみは残す(キーボードのフォーカスを失わない)。その間のドロップは受けない
    const sortable = canEdit;
    content = (
      <SortableArea
        id="status-list"
        nameOf={(id) => statuses.find((s) => s.id === id)?.name ?? ""}
        onDrop={(activeId, overId) => {
          const ids = statusDropOrder(statuses, activeId, overId);
          if (ids !== null && !reorder.isPending) reorder.mutate(ids);
        }}
      >
        {categories.map(({ key, label }) => {
          const inCategory = statuses.filter((s) => s.category === key);
          return (
            <div key={key} className="flex flex-col gap-2">
              <div className="flex items-center gap-2">
                <StatusIcon category={key} color={inCategory[0]?.color ?? COLOR_CHOICES[0].value} size={14} />
                <h3 className="m-0 flex-1 text-sm font-semibold">{label}</h3>
                {canEdit && (
                  <IconButton
                    size="sm"
                    label={`${label} にステータスを追加`}
                    onClick={() => setEditing({ kind: "new", category: key })}
                    icon={<Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                  />
                )}
              </div>
              <SortableContext items={inCategory.map((s) => s.id)} strategy={verticalListSortingStrategy}>
                <RowList label={label}>
                  {inCategory.map((s) => (
                    <SortableRow key={s.id} id={s.id} name={s.name} sortable={sortable && editing?.kind !== "edit"}>
                      {editing?.kind === "edit" && editing.id === s.id ? (
                        <NameColorForm
                          nameLabel="ステータス名"
                          initialName={s.name}
                          initialColor={s.color}
                          duplicate={s.category === "canceled" ? s.duplicate : undefined}
                          pending={update.isPending}
                          onSubmit={(name, color, duplicate) =>
                            update.mutate({ status: s, name, color, duplicate }, { onSuccess: () => setEditing(null) })
                          }
                          onCancel={() => setEditing(null)}
                        />
                      ) : (
                        <>
                          <ColorDot color={s.color} />
                          <span className="flex min-w-0 flex-1 items-center gap-2">
                            <span className="truncate">{s.name}</span>
                            {s.duplicate && (
                              <Chip>
                                <Copy aria-hidden="true" className="size-3" strokeWidth={2} />
                                重複
                              </Chip>
                            )}
                          </span>
                          {canEdit && (
                            <Menu
                              trigger={
                                <IconButton
                                  size="sm"
                                  label={`${s.name} のメニュー`}
                                  icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={2} />}
                                />
                              }
                              items={[
                                { label: "編集", onSelect: () => setEditing({ kind: "edit", id: s.id }) },
                                { label: "削除", danger: true, onSelect: () => setDeleting(s) },
                              ]}
                            />
                          )}
                        </>
                      )}
                    </SortableRow>
                  ))}
                </RowList>
              </SortableContext>
              {editing?.kind === "new" && editing.category === key && (
                <div className="rounded-card border border-line bg-surface px-3 py-2">
                  <NameColorForm
                    nameLabel="ステータス名"
                    initialName=""
                    initialColor={COLOR_CHOICES[0].value}
                    duplicate={key === "canceled" ? false : undefined}
                    pending={create.isPending}
                    onSubmit={(name, color, duplicate) =>
                      create.mutate({ name, color, category: key, duplicate }, { onSuccess: () => setEditing(null) })
                    }
                    onCancel={() => setEditing(null)}
                  />
                </div>
              )}
            </div>
          );
        })}
      </SortableArea>
    );
  }

  return (
    <SettingsSection
      title="ステータス"
      description="ワークスペースのすべてのプロジェクトで使います。分類は 7 つで固定で、ステータスは分類の中で自由に足せます"
    >
      {content}
      <p className="m-0 text-xs text-ink-sub">
        キャンセルの分類のステータスに「重複扱い」を付けると、そのステータスにしたとき元のタスクを選ぶ欄が出ます。色の点は一覧・ボード・ガントで使います
      </p>
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="ステータスを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              // 失敗(409 など)でも閉じる。理由は通知で伝える
              onClick={() => deleting && remove.mutate(deleting.id, { onSettled: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          {deleting?.name} を削除します。使っているタスクがある・分類の最後の 1 つのステータスは削除できません
        </p>
      </Dialog>
    </SettingsSection>
  );
}
