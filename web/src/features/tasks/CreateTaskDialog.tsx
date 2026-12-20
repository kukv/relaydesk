import { useMutation, useQueryClient } from "@tanstack/react-query";
import { ChevronDown } from "lucide-react";
import { useId, useState, type FormEvent, type ReactNode } from "react";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { Dialog } from "../../ui/Dialog";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { Select } from "../../ui/Select";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { useMembers } from "../workspace/useMembers";
import { AssigneePicker } from "./AssigneePicker";
import { assigneeName } from "./assignees";
import { useLabels, useStatuses, useTeams } from "./useTasks";

type TaskCreateInput = components["schemas"]["TaskCreateInput"];

type Props = {
  workspaceId: string;
  projectId: string;
  // 子タスクを作るときの親
  parentId?: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // 渡すと「作成して開く」を出し、作ったタスクのキーで呼ぶ
  onOpenTask?: (taskKey: string) => void;
};

function createFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) {
    return "このプロジェクトにタスクを作る権限がありません";
  }
  if (error instanceof ApiError && error.status === 400) {
    return "入力を確かめてください(タイトルは 1 文字以上)";
  }
  return "タスクを作れませんでした。時間をおいてもう一度試してください";
}

// 項目の名前と、Picker を浮かせて開くボタン
function PickerField({
  label,
  text,
  children,
}: {
  label: string;
  text: string;
  children: ReactNode;
}) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-xs font-medium text-ink">{label}</span>
      <Popover
        label={label}
        trigger={
          <Button variant="secondary" aria-label={`${label}: ${text}`} className="justify-between">
            <span className="truncate">{text}</span>
            <ChevronDown aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={2} />
          </Button>
        }
      >
        {children}
      </Popover>
    </div>
  );
}

// 見本 5 節「ダイアログ(タスク作成)」。タイトルは必須、他は任意(ステータスを選ばなければサーバの既定)
export function CreateTaskDialog(props: Props) {
  // 開くたびに入力を空から始める(閉じている間は描かない)
  return props.open ? <CreateTaskForm {...props} /> : null;
}

function CreateTaskForm({ workspaceId, projectId, parentId, onOpenChange, onOpenTask }: Props) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const formId = useId();
  const statuses = useStatuses(workspaceId).data ?? [];
  const members = useMembers(workspaceId).data ?? [];
  const teams = useTeams(workspaceId).data ?? [];
  const labels = useLabels(workspaceId).data ?? [];

  const [title, setTitle] = useState("");
  const [body, setBody] = useState("");
  const [statusId, setStatusId] = useState<string | undefined>(undefined);
  const [dueDate, setDueDate] = useState("");
  const [assignees, setAssignees] = useState<components["schemas"]["TaskAssignee"][]>([]);
  const [labelIds, setLabelIds] = useState<string[]>([]);

  // 重複扱いのステータスは重複元が要るので、作るときには選ばせない
  const statusOptions = [...statuses]
    .filter((s) => !s.duplicate)
    .sort((a, b) => a.position - b.position)
    .map((s) => ({
      value: s.id,
      label: (
        <span className="flex min-w-0 items-center gap-2">
          <ColorDot color={s.color} />
          <span className="truncate">{s.name}</span>
        </span>
      ),
      text: s.name,
    }));

  const create = useMutation({
    // openAfter: 作った後にタスクを開くか(「作成して開く」)
    mutationFn: async (openAfter: boolean) => {
      const input: TaskCreateInput = { title: title.trim() };
      if (body.trim() !== "") input.body = body;
      if (parentId !== undefined) input.parentId = parentId;
      if (statusId !== undefined) input.statusId = statusId;
      if (dueDate !== "") input.dueDate = dueDate;
      if (assignees.length > 0) input.assignees = assignees;
      if (labelIds.length > 0) input.labelIds = labelIds;
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/tasks", {
        params: { path: { workspaceId, projectId } },
        body: input,
      });
      if (data === undefined) throw new Error("empty task response");
      return { task: data, openAfter };
    },
    onSuccess: async ({ task, openAfter }) => {
      await queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, projectId] });
      onOpenChange(false);
      if (openAfter) onOpenTask?.(task.key);
    },
  });

  const canSubmit = title.trim() !== "" && !create.isPending;
  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    if (canSubmit) create.mutate(false);
  };

  const names = (keys: string[], all: { key: string; label: string }[]) =>
    keys.map((k) => all.find((c) => c.key === k)?.label ?? "不明").join("、");

  return (
    <Dialog
      open
      onOpenChange={onOpenChange}
      size="wide"
      title={parentId === undefined ? "タスクを作る" : "子タスクを作る"}
      footer={
        <>
          {create.isError && (
            <p role="alert" className="m-0 mr-auto self-center text-xs text-danger-ink">
              {createFailedMessage(create.error)}
            </p>
          )}
          {onOpenTask && (
            <Button
              variant="secondary"
              disabled={!canSubmit}
              loading={create.isPending && create.variables === true}
              onClick={() => create.mutate(true)}
            >
              作成して開く
            </Button>
          )}
          <Button
            variant="primary"
            type="submit"
            form={formId}
            disabled={!canSubmit}
            loading={create.isPending && create.variables === false}
          >
            作成
          </Button>
        </>
      }
    >
      <form
        id={formId}
        onSubmit={onSubmit}
        className="flex flex-col gap-3 min-[840px]:grid min-[840px]:grid-cols-[minmax(0,1fr)_14rem] min-[840px]:items-start min-[840px]:gap-4"
      >
        <div className="flex flex-col gap-3">
          <TextField
            label="タイトル"
            value={title}
            required
            autoFocus
            onChange={(e) => setTitle(e.target.value)}
            onKeyDown={(e) => {
              // 変換確定の Enter で送らない(Safari は isComposing が偽で keyCode 229)
              if (e.key === "Enter" && (e.nativeEvent.isComposing || e.keyCode === 229)) e.preventDefault();
            }}
          />
          <TextArea
            label="本文"
            rows={10}
            value={body}
            onChange={(e) => setBody(e.target.value)}
            hint="Markdown が使えます"
          />
        </div>
        <div className="flex flex-col gap-3">
          <Select
            label="ステータス"
            value={statusId}
            onValueChange={setStatusId}
            options={statusOptions}
            placeholder="既定のステータス"
          />
          <TextField label="期限" type="date" value={dueDate} onChange={(e) => setDueDate(e.target.value)} />
          <PickerField
            label="担当者"
            text={
              assignees.length > 0 ? assignees.map((a) => assigneeName(a, members, teams)).join("、") : "未割り当て"
            }
          >
            <AssigneePicker initial={assignees} members={members} teams={teams} onChange={setAssignees} />
          </PickerField>
          <PickerField
            label="ラベル"
            text={labelIds.length > 0 ? names(labelIds, labels.map((l) => ({ key: l.id, label: l.name }))) : "なし"}
          >
            <Picker
              items={labels}
              getKey={(l) => l.id}
              getLabel={(l) => l.name}
              renderItem={(l) => (
                <>
                  <ColorDot color={l.color} />
                  {l.name}
                </>
              )}
              selected={labelIds}
              multiple
              onChange={setLabelIds}
              placeholder="ラベルを探す…"
            />
          </PickerField>
        </div>
      </form>
    </Dialog>
  );
}
