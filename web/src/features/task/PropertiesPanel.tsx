import { Bell, BellOff, Flag } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { ColorDot } from "../../ui/ColorDot";
import { LabelChip } from "../../ui/LabelChip";
import { Menu } from "../../ui/Menu";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { StatusIcon } from "../../ui/StatusIcon";
import { CellButton } from "../../ui/Table";
import { AssigneePicker } from "../tasks/AssigneePicker";
import { assigneeName } from "../tasks/assignees";
import { dateTimeText, shortDay, todayString } from "../tasks/dates";
import { StatusMenu } from "../tasks/StatusMenu";
import type { TaskUpdateInput } from "../tasks/useTasks";
import { compareKey, type Label, type Milestone, type Property, type Status, type Task, type Team } from "../tasks/view";
import type { Member } from "../workspace/useMembers";
import { DateField, PropertyEditor, propertyText } from "./PropertyEditor";
import type { RuleNames } from "../rules/useRules";
import { actorName, lastUpdatedBy, type Activity } from "./useTask";

// 詳細の右の欄(見本 A-detail の aside、デザイン §8.5)。標準の項目とカスタムプロパティを「プロパティ」1 つにまとめ、
// その下に作成者・作成日時・最終更新日・最終更新者を別の行で出す。権限が足りなければ値を読み取りで出す

type Props = {
  workspaceId: string;
  task: Task;
  // 同じプロジェクトのタスクの全件(親タスクの表示と候補に使う)
  tasks: Task[];
  canEdit: boolean;
  statuses: Status[];
  members: Member[];
  teams: Team[];
  labels: Label[];
  milestones: Milestone[];
  // プロジェクトで出すプロパティ(visibleProperties の結果)
  properties: Property[];
  // 読み込み中は undefined(最終更新者を「—」にする)
  activities: Activity[] | undefined;
  // 最終更新者がルールのときの名前(読み込み中は無い)
  ruleName?: RuleNames;
  onPatch: (patch: TaskUpdateInput) => void;
  subscribed: boolean | undefined;
  onToggleSubscription: (subscribe: boolean) => void;
  subscriptionPending: boolean;
};

const muted = <span className="text-ink-sub">—</span>;

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <>
      <dt className="text-xs text-ink-sub">{term}</dt>
      <dd className="m-0 flex min-h-7 min-w-0 flex-wrap items-center gap-1 px-1.5">{children}</dd>
    </>
  );
}

function LabelPicker({ task, labels, onChange }: { task: Task; labels: Label[]; onChange: (ids: string[]) => void }) {
  const [keys, setKeys] = useState(task.labelIds);
  return (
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
      selected={keys}
      multiple
      onChange={(next) => {
        setKeys(next);
        onChange(next);
      }}
      placeholder="ラベルを探す…"
    />
  );
}

// 親タスクの選択。候補は同じプロジェクトの親を持たないタスク。先頭の「なし」で親から外す
const noParent = "none";
function ParentPicker({ task, tasks, onChange }: { task: Task; tasks: Task[]; onChange: (id: string | null) => void }) {
  const candidates = tasks.filter((t) => t.id !== task.id && t.parentId === undefined).sort(compareKey);
  return (
    <Picker
      items={[{ id: noParent, label: "なし" }, ...candidates.map((t) => ({ id: t.id, label: `${t.key} ${t.title}` }))]}
      getKey={(o) => o.id}
      getLabel={(o) => o.label}
      selected={[task.parentId ?? noParent]}
      onChange={([id]) => onChange(id === noParent ? null : id)}
      placeholder="親タスクを探す…"
    />
  );
}

export function PropertiesPanel({
  workspaceId,
  task,
  tasks,
  canEdit,
  statuses,
  members,
  teams,
  labels,
  milestones,
  properties,
  activities,
  ruleName,
  onPatch,
  subscribed,
  onToggleSubscription,
  subscriptionPending,
}: Props) {
  const today = todayString();
  const status = statuses.find((s) => s.id === task.statusId);
  const statusView = status ? (
    <>
      <StatusIcon category={status.category} color={status.color} size={14} />
      <span className="truncate">{status.name}</span>
    </>
  ) : (
    <span className="text-ink-sub">不明なステータス</span>
  );

  const assignees =
    task.assignees.length === 0 ? (
      <span className="text-ink-sub">未割り当て</span>
    ) : (
      <span className="flex min-w-0 flex-col gap-0.5">
        {task.assignees.map((a) => {
          const name = assigneeName(a, members, teams);
          return (
            <span key={a.id} className="flex min-w-0 items-center gap-1.5">
              <Avatar kind={a.kind} name={name} size="sm" />
              <span className="truncate">{name}</span>
            </span>
          );
        })}
      </span>
    );
  const assigneeText =
    task.assignees.length === 0 ? "未割り当て" : task.assignees.map((a) => assigneeName(a, members, teams)).join("、");

  const milestone = milestones.find((m) => m.id === task.milestoneId);
  const milestoneView = milestone ? (
    <>
      <Flag aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={1.8} />
      <span className="truncate">{milestone.name}</span>
    </>
  ) : (
    <span className="text-ink-sub">なし</span>
  );

  const [pickingParent, setPickingParent] = useState(false);
  const parent = tasks.find((t) => t.id === task.parentId);
  // 親子は 1 段だけなので、子を持つタスクには親タスクの行を出さない
  const hasChildren = tasks.some((t) => t.parentId === task.id);
  const parentText = parent ? `${parent.key} ${parent.title}` : task.parentId === undefined ? "なし" : "—";
  const parentView = <span className={parent ? "truncate" : "text-ink-sub"}>{parentText}</span>;

  const taskLabels = task.labelIds.flatMap((id) => labels.filter((l) => l.id === id));
  const labelView =
    taskLabels.length === 0 ? (
      <span className="text-ink-sub">なし</span>
    ) : (
      taskLabels.map((l) => <LabelChip key={l.id} name={l.name} color={l.color} />)
    );

  const valueOf = (propertyId: string) => task.properties.find((v) => v.propertyId === propertyId)?.value ?? null;
  const updatedBy = activities === undefined ? undefined : actorName(lastUpdatedBy(activities, task), members, ruleName);

  return (
    <aside aria-label="プロパティ" className="flex flex-col gap-4 px-5 py-4">
      <h2 className="m-0 text-2xs font-semibold tracking-wide text-ink-sub">プロパティ</h2>
      <dl className="m-0 grid grid-cols-[88px_minmax(0,1fr)] items-center gap-x-2 gap-y-1 text-ui text-ink">
        <Row term="ステータス">
          {canEdit ? (
            <StatusMenu
              workspaceId={workspaceId}
              task={task}
              statuses={statuses}
              onChange={onPatch}
              trigger={
                <CellButton aria-label={`ステータス: ${status?.name ?? "不明なステータス"}`} className="w-full">
                  {statusView}
                </CellButton>
              }
            />
          ) : (
            statusView
          )}
        </Row>
        <Row term="担当者">
          {canEdit ? (
            <Popover
              label="担当者"
              trigger={
                <CellButton aria-label={`担当者: ${assigneeText}`} className="w-full">
                  {assignees}
                </CellButton>
              }
            >
              <AssigneePicker
                initial={task.assignees}
                members={members}
                teams={teams}
                onChange={(next) => onPatch({ assignees: next })}
              />
            </Popover>
          ) : (
            assignees
          )}
        </Row>
        <Row term="マイルストーン">
          {canEdit ? (
            <Menu
              trigger={
                <CellButton aria-label={`マイルストーン: ${milestone?.name ?? "なし"}`} className="w-full">
                  {milestoneView}
                </CellButton>
              }
              items={[
                ...milestones.map((m) => ({
                  key: m.id,
                  label: m.name,
                  checked: m.id === task.milestoneId,
                  onSelect: () => {
                    if (m.id !== task.milestoneId) onPatch({ milestoneId: m.id });
                  },
                })),
                {
                  key: "none",
                  label: "なし",
                  checked: task.milestoneId === undefined,
                  onSelect: () => {
                    if (task.milestoneId !== undefined) onPatch({ milestoneId: null });
                  },
                },
              ]}
            />
          ) : (
            milestoneView
          )}
        </Row>
        {!hasChildren && (
          <Row term="親タスク">
            {canEdit ? (
              <Popover
                label="親タスク"
                open={pickingParent}
                onOpenChange={setPickingParent}
                trigger={
                  <CellButton aria-label={`親タスク: ${parentText}`} className="w-full">
                    {parentView}
                  </CellButton>
                }
              >
                <ParentPicker
                  task={task}
                  tasks={tasks}
                  onChange={(id) => {
                    if (id !== (task.parentId ?? null)) onPatch({ parentId: id });
                    setPickingParent(false);
                  }}
                />
              </Popover>
            ) : (
              parentView
            )}
          </Row>
        )}
        <Row term="開始日">
          {canEdit ? (
            <DateField label="開始日" value={task.startDate} onChange={(v) => onPatch({ startDate: v })} />
          ) : task.startDate ? (
            <span className="tabular-nums">{shortDay(task.startDate, today)}</span>
          ) : (
            muted
          )}
        </Row>
        <Row term="期限">
          {canEdit ? (
            <DateField label="期限" value={task.dueDate} onChange={(v) => onPatch({ dueDate: v })} />
          ) : task.dueDate ? (
            <span className="tabular-nums">{shortDay(task.dueDate, today)}</span>
          ) : (
            muted
          )}
        </Row>
        <Row term="ラベル">
          {canEdit ? (
            <Popover
              label="ラベル"
              trigger={
                <CellButton
                  aria-label={`ラベル: ${taskLabels.length === 0 ? "なし" : taskLabels.map((l) => l.name).join("、")}`}
                  className="w-full flex-wrap"
                >
                  {labelView}
                </CellButton>
              }
            >
              <LabelPicker task={task} labels={labels} onChange={(ids) => onPatch({ labelIds: ids })} />
            </Popover>
          ) : (
            labelView
          )}
        </Row>
        {properties.map((p) => (
          <Row key={p.id} term={p.name}>
            {canEdit ? (
              <PropertyEditor
                property={p}
                value={valueOf(p.id)}
                members={members}
                onChange={(value) => onPatch({ properties: [{ propertyId: p.id, value }] })}
              />
            ) : (
              <span className="truncate">{propertyText(p, valueOf(p.id), members)}</span>
            )}
          </Row>
        ))}
      </dl>
      <div className="flex flex-col gap-2 border-t border-line pt-3">
        <dl className="m-0 grid grid-cols-[88px_minmax(0,1fr)] items-center gap-x-2 gap-y-1.5 text-xs">
          <dt className="text-ink-sub">作成者</dt>
          <dd className="m-0 px-1.5 text-ink">{actorName(task.createdBy, members)}</dd>
          <dt className="text-ink-sub">作成日時</dt>
          <dd className="m-0 px-1.5 text-ink tabular-nums">{dateTimeText(task.createdAt)}</dd>
          <dt className="text-ink-sub">最終更新日</dt>
          <dd className="m-0 px-1.5 text-ink tabular-nums">{dateTimeText(task.updatedAt)}</dd>
          <dt className="text-ink-sub">最終更新者</dt>
          <dd className="m-0 px-1.5 text-ink">{updatedBy ?? "—"}</dd>
        </dl>
        {subscribed !== undefined && (
          <Button
            variant="secondary"
            size="sm"
            aria-pressed={subscribed}
            loading={subscriptionPending}
            onClick={() => onToggleSubscription(!subscribed)}
            className="self-start"
          >
            {subscribed ? (
              <Bell aria-hidden="true" className="size-3.5" strokeWidth={1.8} />
            ) : (
              <BellOff aria-hidden="true" className="size-3.5" strokeWidth={1.8} />
            )}
            {subscribed ? "購読中" : "購読する"}
          </Button>
        )}
      </div>
    </aside>
  );
}
