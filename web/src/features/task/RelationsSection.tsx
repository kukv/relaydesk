import { useId } from "react";
import type { Status, Task, Team } from "../tasks/view";
import type { Member } from "../workspace/useMembers";
import { LinkedTaskList, LinkedTaskRow } from "./LinkedTaskRow";
import { useRelationMutations } from "./useRelationMutations";
import { isGone, useRelations, useTask, type TaskRelation } from "./useTask";

// 詳細の関連(デザイン §8.5)。種類ごとに見出しを分け、子タスクと同じ形の一覧で出す。関連の無い種類は出さない。
// 追加は「その他の操作」(TaskPage)から AddRelationDialog で行う。
// API は相手のタスクの ID だけを返すので、相手は ID で取って出す(別のプロジェクトのタスクでもよい)

type Props = {
  workspaceId: string;
  task: Task;
  statuses: Status[];
  members: Member[];
  teams: Team[];
  canEdit: boolean;
  onNavigate: (href: string) => void;
};

// 見出しを出す順
const labels = ["ブロックされている", "ブロックしている", "関連", "重複元", "重複", "複製元", "複製"] as const;

/** 関連の種類と向きを、このタスクから見た相手の呼び名にする。 */
export function relationLabel(r: Pick<TaskRelation, "kind" | "direction">): (typeof labels)[number] {
  switch (r.kind) {
    case "blocks":
      return r.direction === "outgoing" ? "ブロックしている" : "ブロックされている";
    case "duplicate":
      // outgoing はこのタスクが相手の重複、incoming は相手がこのタスクの重複
      return r.direction === "outgoing" ? "重複元" : "重複";
    case "cloned":
      // outgoing はこのタスクが相手の複製、incoming は相手がこのタスクの複製
      return r.direction === "outgoing" ? "複製元" : "複製";
    default:
      return "関連";
  }
}

export function RelationsSection(props: Props) {
  const relations = useRelations(props.workspaceId, props.task.id);
  const headingId = useId();
  if (relations.isError && relations.data === undefined) {
    return (
      <section aria-labelledby={headingId} className="flex flex-col gap-2">
        <h2 id={headingId} className="m-0 text-ui font-semibold">
          関連
        </h2>
        <p className="m-0 text-xs text-ink-sub">関連を読み込めませんでした</p>
      </section>
    );
  }
  return labels.map((label) => {
    const list = (relations.data ?? []).filter((r) => relationLabel(r) === label);
    return list.length > 0 && <RelationGroup key={label} {...props} label={label} relations={list} />;
  });
}

function RelationGroup({
  label,
  relations,
  ...props
}: Props & { label: string; relations: TaskRelation[] }) {
  const headingId = useId();
  const { remove } = useRelationMutations(props.workspaceId, props.task.id);
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <h2 id={headingId} className="m-0 text-ui font-semibold">
        {label}
      </h2>
      <LinkedTaskList canEdit={props.canEdit}>
        {relations.map((r) => (
          <RelationRow key={r.id} {...props} relation={r} onUnlink={props.canEdit ? () => remove.mutate(r) : undefined} />
        ))}
      </LinkedTaskList>
    </section>
  );
}

function RelationRow({
  workspaceId,
  relation,
  statuses,
  members,
  teams,
  onUnlink,
  onNavigate,
}: Props & { relation: TaskRelation; onUnlink?: () => void }) {
  const { data: other, error } = useTask(workspaceId, relation.taskId);
  const failed = isGone(error) ? "見られないタスク" : "タスクを読み込めませんでした";
  return (
    <LinkedTaskRow
      workspaceId={workspaceId}
      task={other}
      placeholder={error ? failed : undefined}
      status={statuses.find((s) => s.id === other?.statusId)}
      members={members}
      teams={teams}
      onUnlink={onUnlink}
      onNavigate={onNavigate}
    />
  );
}
