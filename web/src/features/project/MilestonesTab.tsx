import { Flag, Pencil, Plus, Trash2 } from "lucide-react";
import { useId, useState } from "react";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Select } from "../../ui/Select";
import { Spinner } from "../../ui/Spinner";
import { Table, Td, Th } from "../../ui/Table";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { useMilestones } from "../tasks/useTasks";
import type { Milestone } from "../tasks/view";
import { periodText, ProjectStatusIcon, projectStatusLabels } from "./ProjectLayout";
import {
  milestonePatch,
  useCreateMilestone,
  useDeleteMilestone,
  useProject,
  useUpdateMilestone,
} from "./useProject";

type Props = { workspaceId: string; projectId: string };

const statusOptions = (Object.keys(projectStatusLabels) as Milestone["status"][]).map((value) => ({
  value,
  label: projectStatusLabels[value],
}));

// 空の日付は undefined(本文から省く = 期間なし)
const day = (s: string) => (s === "" ? undefined : s);

/** プロジェクトの「マイルストーン」タブ。作成・変更・削除は owner と participant。 */
export function MilestonesTab({ workspaceId, projectId }: Props) {
  const project = useProject(workspaceId, projectId).data;
  const milestones = useMilestones(workspaceId, projectId);
  const create = useCreateMilestone(workspaceId, projectId);
  const update = useUpdateMilestone(workspaceId, projectId);
  const remove = useDeleteMilestone(workspaceId, projectId);
  const [creating, setCreating] = useState(false);
  const [editing, setEditing] = useState<Milestone | null>(null);
  const [deleting, setDeleting] = useState<Milestone | null>(null);
  const canEdit = project?.myRole === "owner" || project?.myRole === "participant";

  if (milestones.isError && milestones.data === undefined) {
    return (
      <ErrorState
        message="マイルストーンを読み込めませんでした"
        onRetry={() => void milestones.refetch()}
        retrying={milestones.isFetching}
      />
    );
  }
  if (milestones.data === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }

  return (
    <div className="flex flex-col gap-3">
      {canEdit && (
        <div className="flex justify-end">
          <Button variant="primary" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            マイルストーンを追加
          </Button>
        </div>
      )}
      {milestones.data.length === 0 ? (
        <EmptyState
          icon={<Flag aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="マイルストーンはまだありません"
          description="リリースなどの区切りを作ると、タスクをまとめてガントで期限を確かめられます"
        />
      ) : (
        <Table className="min-w-[560px]">
          <thead>
            <tr>
              <Th>名前</Th>
              <Th>期間</Th>
              <Th>ステータス</Th>
              {canEdit && (
                <Th className="w-20">
                  <span className="sr-only">操作</span>
                </Th>
              )}
            </tr>
          </thead>
          <tbody>
            {milestones.data.map((m) => (
              <tr key={m.id}>
                <Td>
                  <span className="font-medium">{m.name}</span>
                  {m.description !== "" && <span className="block truncate text-xs text-ink-sub">{m.description}</span>}
                </Td>
                <Td className="tabular-nums">{periodText(m.startDate, m.dueDate) ?? "—"}</Td>
                <Td>
                  <span className="inline-flex items-center gap-1.5">
                    <ProjectStatusIcon status={m.status} />
                    {projectStatusLabels[m.status]}
                  </span>
                </Td>
                {canEdit && (
                  <Td>
                    <span className="flex justify-end gap-1">
                      <IconButton
                        size="sm"
                        label={`${m.name} を編集`}
                        onClick={() => setEditing(m)}
                        icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
                      />
                      <IconButton
                        size="sm"
                        label={`${m.name} を削除`}
                        onClick={() => setDeleting(m)}
                        icon={<Trash2 aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
                      />
                    </span>
                  </Td>
                )}
              </tr>
            ))}
          </tbody>
        </Table>
      )}

      {creating && (
        <MilestoneDialog
          title="マイルストーンを追加"
          submitLabel="追加する"
          saving={create.isPending}
          onClose={() => setCreating(false)}
          onSubmit={(v) =>
            create.mutate(
              { name: v.name, description: v.description, startDate: day(v.startDate), dueDate: day(v.dueDate) },
              { onSuccess: () => setCreating(false) },
            )
          }
        />
      )}
      {editing !== null && (
        <MilestoneDialog
          title="マイルストーンを編集"
          submitLabel="保存"
          milestone={editing}
          saving={update.isPending}
          onClose={() => setEditing(null)}
          onSubmit={(v) => {
            // フォームが全部の項目を持つので、送るのはフォームの値(全置換)
            update.mutate(
              {
                milestoneId: editing.id,
                body: milestonePatch(editing, {
                  name: v.name,
                  description: v.description,
                  startDate: day(v.startDate),
                  dueDate: day(v.dueDate),
                  status: v.status,
                }),
              },
              { onSuccess: () => setEditing(null) },
            );
          }}
        />
      )}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="マイルストーンを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSuccess: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          「{deleting?.name}」を削除します。付いているタスクからは外れます(タスクは消えません)
        </p>
      </Dialog>
    </div>
  );
}

type Values = { name: string; description: string; startDate: string; dueDate: string; status: Milestone["status"] };

// 作成と編集の入力。ステータスは編集のときだけ選ぶ(作るときはサーバが未着手にする)
function MilestoneDialog({
  title,
  submitLabel,
  milestone,
  saving,
  onClose,
  onSubmit,
}: {
  title: string;
  submitLabel: string;
  milestone?: Milestone;
  saving: boolean;
  onClose: () => void;
  onSubmit: (values: Values) => void;
}) {
  const formId = useId();
  const [values, setValues] = useState<Values>({
    name: milestone?.name ?? "",
    description: milestone?.description ?? "",
    startDate: milestone?.startDate ?? "",
    dueDate: milestone?.dueDate ?? "",
    status: milestone?.status ?? "not_started",
  });
  const set = (change: Partial<Values>) => setValues((v) => ({ ...v, ...change }));
  const ready = values.name.trim() !== "";
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={title}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={saving}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !saving) onSubmit({ ...values, name: values.name.trim() });
        }}
      >
        <TextField label="名前" value={values.name} onChange={(e) => set({ name: e.target.value })} required />
        <TextArea label="説明" rows={3} value={values.description} onChange={(e) => set({ description: e.target.value })} />
        <div className="grid grid-cols-2 gap-3">
          <TextField
            label="開始日"
            type="date"
            value={values.startDate}
            onChange={(e) => set({ startDate: e.target.value })}
          />
          <TextField label="期限" type="date" value={values.dueDate} onChange={(e) => set({ dueDate: e.target.value })} />
        </div>
        {milestone !== undefined && (
          <Select
            label="ステータス"
            value={values.status}
            onValueChange={(v) => set({ status: v as Milestone["status"] })}
            options={statusOptions}
          />
        )}
      </form>
    </Dialog>
  );
}
