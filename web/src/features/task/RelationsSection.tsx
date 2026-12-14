import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Plus, X } from "lucide-react";
import { useId, useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { spaClick } from "../../app/spaLink";
import { ActionList } from "../../ui/ActionList";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { IconButton } from "../../ui/IconButton";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { maxSearchLength, searchLength, useSearch } from "../search/useSearch";
import type { Status, Task } from "../tasks/view";
import { useRelations, useTask, type TaskRelation, type TaskRelationKind } from "./useTask";

// 詳細の「関連」(デザイン §8.5: blocks / is blocked by / relates to / duplicates / is duplicated by。子タスクと同じ形の一覧と「+ 追加」)。
// API は相手のタスクの ID だけを返すので、相手は ID で取って出す(別のプロジェクトのタスクでもよい)。
// 追加の相手はワークスペースの検索で探す(プロジェクトをまたいでよい。見られるかはサーバが決める)

type Props = {
  workspaceId: string;
  task: Task;
  statuses: Status[];
  canEdit: boolean;
  onNavigate: (href: string) => void;
};

/** 関連の種類と向きを、このタスクから見た言葉にする。 */
export function relationLabel(r: Pick<TaskRelation, "kind" | "direction">): string {
  switch (r.kind) {
    case "blocks":
      return r.direction === "outgoing" ? "blocks" : "is blocked by";
    case "duplicate":
      // outgoing はこのタスクが相手の重複(duplicates)、incoming は相手がこのタスクの重複(is duplicated by)
      return r.direction === "outgoing" ? "duplicates" : "is duplicated by";
    case "cloned":
      // outgoing はこのタスクが複製(cloned)、incoming は相手がこのタスクの複製(is cloned by)
      return r.direction === "outgoing" ? "cloned" : "is cloned by";
    default:
      return "relates to";
  }
}

// 足せる種類。「is blocked by」は相手のタスクから見た blocks として足す(API の関連は向きを持たないため)。
// 重複はステータスを重複扱いにするときに重複元を選んで作る
type AddChoice = { key: string; label: string; kind: TaskRelationKind; reverse: boolean };
const addChoices: AddChoice[] = [
  { key: "blocks", label: "blocks", kind: "blocks", reverse: false },
  { key: "blocked", label: "is blocked by", kind: "blocks", reverse: true },
  { key: "related", label: "relates to", kind: "related", reverse: false },
];

function failedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) return "その関連はすでにあります";
  if (error instanceof ApiError && error.status === 403) return "関連を変える権限がありません";
  if (error instanceof ApiError && error.status === 400) return "このタスクとは関連を付けられません";
  if (error instanceof ApiError && error.status === 404) return "相手のタスクは見られなくなりました";
  return "関連を変えられませんでした。時間をおいてもう一度試してください";
}

function RelationRow({
  workspaceId,
  relation,
  statuses,
  canEdit,
  onRemove,
  onNavigate,
}: {
  workspaceId: string;
  relation: TaskRelation;
  statuses: Status[];
  canEdit: boolean;
  onRemove: () => void;
  onNavigate: (href: string) => void;
}) {
  const other = useTask(workspaceId, relation.taskId).data;
  const status = statuses.find((s) => s.id === other?.statusId);
  const href = other ? `/w/${workspaceId}/tasks/${other.key}` : undefined;
  return (
    // スマホは行・リンク・外すボタンをタップ対象 44px にする。列の幅は一覧(ul)の grid が決め、行は subgrid でそれに乗る
    <li className="col-span-full grid h-11 grid-cols-subgrid items-center border-b border-line-soft px-3 last:border-b-0 min-[840px]:h-9">
      <span className="text-xs text-ink-sub">{relationLabel(relation)}</span>
      {other && href ? (
        <>
          <a
            href={href}
            onClick={(e) => spaClick(e, onNavigate)}
            className="flex items-center self-stretch whitespace-nowrap text-ink-sub tabular-nums"
          >
            {other.key}
          </a>
          <a
            href={href}
            onClick={(e) => spaClick(e, onNavigate)}
            className="flex min-w-0 items-center self-stretch font-medium text-ink"
          >
            <span className="truncate">{other.title}</span>
          </a>
          {status ? (
            <span className="flex items-center gap-1.5 text-xs text-ink-sub">
              <ColorDot color={status.color} />
              {status.name}
            </span>
          ) : (
            <span />
          )}
        </>
      ) : (
        <span className="col-span-3 text-ink-sub">読み込み中…</span>
      )}
      {canEdit && (
        <IconButton
          size="sm"
          label={other ? `${other.key} との関連を外す` : "関連を外す"}
          className="max-[839px]:size-11"
          onClick={onRemove}
          icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
        />
      )}
    </li>
  );
}

// 相手のタスクを検索 API で探す Picker(検索ダイアログと同じ useSearch。打ち終えて 250ms 後に探す)。入力が空の間は探さず、IME の変換中の文字でも探さない(Picker が知らせない)
function RelationTaskPicker({
  workspaceId,
  exclude,
  placeholder,
  onSelect,
}: {
  workspaceId: string;
  // 自分自身と、すでに関連のあるタスク
  exclude: Set<string>;
  placeholder: string;
  onSelect: (taskId: string) => void;
}) {
  const [query, setQuery] = useState("");
  const { query: search, term } = useSearch(workspaceId, query);
  const trimmed = query.trim();
  const tooLong = searchLength(query) > maxSearchLength;
  // 空・長すぎる入力では前の結果を残さない
  const items = trimmed === "" || tooLong ? [] : (search.data?.tasks ?? []).filter((t) => !exclude.has(t.id));
  const emptyText =
    trimmed === ""
      ? "タイトルの一部を入力してください"
      : tooLong
        ? `${maxSearchLength} 文字までで入力してください`
        : search.isError && term === trimmed
          ? "探せませんでした。時間をおいてもう一度試してください"
          : term !== trimmed || search.isPending
            ? "探しています…"
            : "一致するタスクがありません";
  return (
    <Picker
      items={items}
      getKey={(t) => t.id}
      getLabel={(t) => `${t.key} ${t.title}`}
      selected={[]}
      onChange={([id]) => onSelect(id)}
      onQueryChange={setQuery}
      emptyText={emptyText}
      placeholder={placeholder}
    />
  );
}

export function RelationsSection({ workspaceId, task, statuses, canEdit, onNavigate }: Props) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const headingId = useId();
  const relations = useRelations(workspaceId, task.id);
  const [adding, setAdding] = useState(false);
  const [choice, setChoice] = useState<AddChoice | null>(null);

  // 両方のタスクの関連と履歴が変わる
  const invalidate = (otherId: string) =>
    Promise.all(
      [task.id, otherId].flatMap((id) => [
        queryClient.invalidateQueries({ queryKey: ["relations", workspaceId, id] }),
        queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, id] }),
      ]),
    );

  const add = useMutation({
    mutationFn: async ({ choice, otherId }: { choice: AddChoice; otherId: string }) => {
      const [from, to] = choice.reverse ? [otherId, task.id] : [task.id, otherId];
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
        params: { path: { workspaceId, taskId: task.id, relationId: relation.id } },
      });
      return relation.taskId;
    },
    onSuccess: invalidate,
    onError: (error) => showNotice(failedMessage(error)),
  });

  const list = relations.data ?? [];
  const exclude = new Set([task.id, ...list.map((r) => r.taskId)]);

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <div className="flex items-center gap-2.5">
        <h2 id={headingId} className="m-0 text-ui font-semibold">
          関連
        </h2>
        {list.length > 0 && <span className="text-xs text-ink-sub tabular-nums">{list.length}</span>}
        <span className="flex-1" />
        {canEdit && (
          <Popover
            label="関連を追加"
            open={adding}
            onOpenChange={(open) => {
              setAdding(open);
              if (!open) setChoice(null);
            }}
            trigger={
              <Button variant="ghost" size="sm" aria-label="関連を追加">
                <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
                追加
              </Button>
            }
          >
            {choice === null ? (
              <ActionList items={addChoices.map((c) => ({ key: c.key, label: c.label, onSelect: () => setChoice(c) }))} />
            ) : (
              <RelationTaskPicker
                workspaceId={workspaceId}
                exclude={exclude}
                placeholder={`${choice.label}タスクを探す…`}
                onSelect={(otherId) => {
                  add.mutate({ choice, otherId });
                  setAdding(false);
                  setChoice(null);
                }}
              />
            )}
          </Popover>
        )}
      </div>
      {relations.isError ? (
        <p className="m-0 text-xs text-ink-sub">関連を読み込めませんでした</p>
      ) : list.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">関連はありません</p>
      ) : (
        // 種類・キー・タイトル・ステータス(・外すボタン)の列。キーとステータスは一番長いものに合わせ、どの行のタイトルも同じ位置から始める
        <ul
          className={`m-0 grid list-none gap-x-2.5 overflow-hidden rounded-card border border-line p-0 ${
            canEdit
              ? "grid-cols-[7rem_minmax(3.5rem,max-content)_minmax(0,1fr)_max-content_max-content]"
              : "grid-cols-[7rem_minmax(3.5rem,max-content)_minmax(0,1fr)_max-content]"
          }`}
        >
          {list.map((r) => (
            <RelationRow
              key={r.id}
              workspaceId={workspaceId}
              relation={r}
              statuses={statuses}
              canEdit={canEdit}
              onRemove={() => remove.mutate(r)}
              onNavigate={onNavigate}
            />
          ))}
        </ul>
      )}
    </section>
  );
}
