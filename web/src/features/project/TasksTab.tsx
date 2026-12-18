import { ListTodo, Plus } from "lucide-react";
import { useRef, useState } from "react";
import { useShortcut } from "../../app/shortcuts";
import { useIsNarrow } from "../../app/useIsNarrow";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Spinner } from "../../ui/Spinner";
import { BoardView } from "../tasks/BoardView";
import { CreateTaskDialog } from "../tasks/CreateTaskDialog";
import { todayString } from "../tasks/dates";
import { GanttView, type GanttHandleRef } from "../tasks/GanttView";
import { ListView } from "../tasks/ListView";
import { TaskFilterBar } from "../tasks/TaskFilterBar";
import {
  useLabels,
  useMilestones,
  useProjectProperties,
  useStatuses,
  useTasks,
  useTeams,
} from "../tasks/useTasks";
import { visibleProperties, type ViewContext, type ViewState } from "../tasks/view";
import { ImportIssueDialog } from "./ImportIssueDialog";
import { useGithubIntegration } from "../settings/useSettings";
import { useMembers } from "../workspace/useMembers";
import { useProjects } from "./useProjects";

type Props = {
  workspaceId: string;
  projectId: string;
  // 表示の状態(URL の search が持つ)
  state: ViewState;
  onChangeState: (next: ViewState) => void;
  onOpenTask: (taskKey: string) => void;
};

// プロジェクトの「タスク」タブ: 絞り込みのツールバーと、リスト・ボード・ガントの表示、タスクの作成
export function TasksTab({ workspaceId, projectId, state, onChangeState, onOpenTask }: Props) {
  const narrow = useIsNarrow();
  const [creating, setCreating] = useState(false);
  const [importing, setImporting] = useState(false);
  const gantt = useRef<GanttHandleRef>(null);
  const project = useProjects(workspaceId).data?.find((p) => p.id === projectId);
  const queries = {
    tasks: useTasks(workspaceId, projectId),
    statuses: useStatuses(workspaceId),
    members: useMembers(workspaceId),
    teams: useTeams(workspaceId),
    labels: useLabels(workspaceId),
    milestones: useMilestones(workspaceId, projectId),
    properties: useProjectProperties(workspaceId, projectId),
  };
  // タスクの作成・編集は owner と participant(読み込み中は出さない)
  const canEdit = project?.myRole === "owner" || project?.myRole === "participant";
  // PR の印は GitHub 連携が有効なときだけ(読み込み中・失敗では出さない。一覧の表示は待たせない)
  const showPullRequests = useGithubIntegration(workspaceId).data?.enabled === true;

  useShortcut("c", (e) => {
    if (!canEdit) return;
    // 開いたダイアログのタイトルに「c」が入らないよう、既定の入力を止める
    e.preventDefault();
    setCreating(true);
  });

  // ガントの「今日へ」
  useShortcut("t", () => gantt.current?.scrollToToday());

  const all = Object.values(queries);
  // 前の値がある取り直しの失敗では描き続ける(一覧と入力中のダイアログを消さない)
  const failed = all.filter((q) => q.isError && q.data === undefined);
  if (failed.length > 0) {
    return (
      <ErrorState
        message="タスクを読み込めませんでした"
        onRetry={() => failed.forEach((q) => void q.refetch())}
        retrying={all.some((q) => q.isFetching)}
      />
    );
  }
  const { tasks, statuses, members, teams, labels, milestones, properties } = queries;
  if (
    tasks.data === undefined ||
    statuses.data === undefined ||
    members.data === undefined ||
    teams.data === undefined ||
    labels.data === undefined ||
    milestones.data === undefined ||
    properties.data === undefined
  ) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }

  const defs = {
    statuses: statuses.data,
    members: members.data,
    teams: teams.data,
    labels: labels.data,
    milestones: milestones.data,
    properties: visibleProperties(properties.data),
  };
  const ctx: ViewContext = { ...defs, today: todayString() };
  const openCreate = () => setCreating(true);

  let body;
  if (tasks.data.length === 0) {
    body = (
      <EmptyState
        icon={<ListTodo aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="タスクはまだありません"
        description={canEdit ? "「新規タスク」から最初のタスクを作れます" : undefined}
      />
    );
  } else if (state.view === "list") {
    body = (
      <ListView
        workspaceId={workspaceId}
        projectId={projectId}
        tasks={tasks.data}
        ctx={ctx}
        state={state}
        canEdit={canEdit}
        showPullRequests={showPullRequests}
        onOpenTask={onOpenTask}
      />
    );
  } else if (state.view === "board") {
    body = (
      <BoardView
        workspaceId={workspaceId}
        tasks={tasks.data}
        ctx={ctx}
        state={state}
        canEdit={canEdit}
        showPullRequests={showPullRequests}
        onOpenTask={onOpenTask}
      />
    );
  } else {
    body = (
      <GanttView
        ref={gantt}
        workspaceId={workspaceId}
        tasks={tasks.data}
        ctx={ctx}
        state={state}
        canEdit={canEdit}
        onOpenTask={onOpenTask}
      />
    );
  }

  return (
    <div className="flex flex-col gap-3.5">
      <TaskFilterBar
        state={state}
        defs={defs}
        onChange={onChangeState}
        // スマホでは右下の作成ボタンにする
        onCreate={canEdit && !narrow ? openCreate : undefined}
        onImportIssue={canEdit ? () => setImporting(true) : undefined}
        onToday={state.view === "gantt" && tasks.data.length > 0 ? () => gantt.current?.scrollToToday() : undefined}
      />
      {body}
      {canEdit && narrow && (
        <IconButton
          label="新規タスク"
          size="fab"
          onClick={openCreate}
          // 下部メニュー(68px)の上に浮かせる
          className="fixed right-4 bottom-[84px] z-30"
          icon={<Plus aria-hidden="true" className="size-5" strokeWidth={2} />}
        />
      )}
      <CreateTaskDialog
        workspaceId={workspaceId}
        projectId={projectId}
        open={creating}
        onOpenChange={setCreating}
        onOpenTask={onOpenTask}
      />
      <ImportIssueDialog
        workspaceId={workspaceId}
        projectId={projectId}
        open={importing}
        onOpenChange={setImporting}
        onOpenTask={onOpenTask}
      />
    </div>
  );
}
