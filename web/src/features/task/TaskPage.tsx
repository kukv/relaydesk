import { useMutation, useQueryClient, type UseInfiniteQueryResult } from "@tanstack/react-query";
import { MoreHorizontal, Pencil } from "lucide-react";
import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { spaClick } from "../../app/spaLink";
import { useIsNarrow } from "../../app/useIsNarrow";
import { Avatar } from "../../ui/Avatar";
import { cx } from "../../ui/cx";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu, type MenuItem } from "../../ui/Menu";
import { Spinner } from "../../ui/Spinner";
import { StatusIcon } from "../../ui/StatusIcon";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { useProjects, type Project } from "../project/useProjects";
import { useRuleNames } from "../rules/useRules";
import { DuplicateOfDialog } from "../tasks/DuplicateOfDialog";
import {
  statusChangePatch,
  useLabels,
  useMilestones,
  useProjectProperties,
  useStatuses,
  useTasks,
  useTeams,
  useUpdateTask,
  type TaskUpdateInput,
} from "../tasks/useTasks";
import {
  compareKey,
  visibleProperties,
  type Label,
  type Milestone,
  type Property,
  type Status,
  type Task,
  type TaskWithBody,
  type Team,
} from "../tasks/view";
import { useSession } from "../session/useSession";
import { useMembers, type Member } from "../workspace/useMembers";
import { useServiceAccounts, withDeletedServiceAccounts } from "../workspace/useServiceAccounts";
import type { ActivityLookups } from "./activity";
import { ActivityFeed, type Older } from "./ActivityFeed";
import { useAgentReviewSettings, useGithubIntegration } from "../settings/useSettings";
import { useAgentRuns } from "./useAgentRuns";
import { useReviewFlows } from "./useReviewFlows";
import { AddRelationDialog } from "./AddRelationDialog";
import { AttachmentImage } from "./AttachmentImage";
import { AttachmentLink } from "./AttachmentLink";
import { AttachFileButton, AttachmentList } from "./AttachmentList";
import { useAttachmentInput } from "./attachments";
import { useMentionInput } from "./useMentionInput";
import { ChildrenSection } from "./ChildrenSection";
import { CommentComposer } from "./CommentComposer";
import { CopyKeyButtons } from "./CopyKeyButtons";
import { LinkPullRequestDialog } from "./LinkPullRequestDialog";
import { LinkTaskDialog } from "./LinkTaskDialog";
import { Markdown } from "./markdown";
import { MoveTaskDialog } from "./MoveTaskDialog";
import { PropertiesPanel } from "./PropertiesPanel";
import { PullRequestsSection } from "./PullRequestsSection";
import { RelationsSection } from "./RelationsSection";
import { relationChoices, type RelationChoice } from "./useRelationMutations";
import {
  useActivities,
  loadOlder,
  useComments,
  useCreateComment,
  useSubscription,
  useTaskByKey,
  type Activity,
} from "./useTask";

// タスク詳細(見本 A-detail、デザイン §8.5)。本文側は タイトル(子タスクは下に親タスク)→ 本文 → 添付 → 子タスク → プルリクエスト → 関連 → アクティビティ → コメント入力、
// 右の欄はプロパティ。プルリクエストと関連は、紐づきが無ければ欄ごと出さない(紐づけは「その他の操作」から行う)。
// 経路に依存しない(遷移は onNavigate、キーの置き換えは onKeyChange で受ける)。

type Props = {
  workspaceId: string;
  taskKey: string;
  // 画面の中のリンク(子タスク・関連・パンくず・一覧へ戻る)と削除の後の遷移
  onNavigate: (href: string) => void;
  // 取り直したタスクのキーが taskKey と違う(別のプロジェクトへ移った)とき。経路は URL を置き換える
  onKeyChange?: (taskKey: string) => void;
  // 受信箱の右のプレビュー。1 列で タイトル(h2。子タスクは下に親タスク)→ プロパティ → 本文 → アクティビティ → コメント入力 だけを出し、
  // 「タスクを開く」で詳細へ移れるようにする(子タスク・関連・添付の一覧・その他の操作は詳細で扱う)
  compact?: boolean;
};

const projectTasksHref = (workspaceId: string, projectId: string) =>
  `/w/${workspaceId}/projects/${projectId}/tasks`;

export function TaskPage({ workspaceId, taskKey, onNavigate, onKeyChange, compact = false }: Props) {
  const queryClient = useQueryClient();
  const result = useTaskByKey(workspaceId, taskKey);
  const { task, isPlaceholder } = result;

  // 移動でキーが変わった。新しいキーでも同じ ID を引けるよう先に入れてから知らせる(読み込み中に戻らず、入力中の値も残る)。
  // 別のタスクへ移った直後は前のタスクを仮に出しているだけなので、前のキーへ戻さない
  useEffect(() => {
    if (task === undefined || isPlaceholder || task.key === taskKey) return;
    queryClient.setQueryData(["task-key", workspaceId, task.key], task.id);
    onKeyChange?.(task.key);
  }, [task, isPlaceholder, taskKey, workspaceId, queryClient, onKeyChange]);

  if (result.gone) {
    // 見ていたタスクが分かればそのプロジェクトの一覧、分からなければプロジェクトの一覧へ
    const href = result.lastSeen
      ? projectTasksHref(workspaceId, result.lastSeen.projectId)
      : `/w/${workspaceId}/projects`;
    return (
      <div className="p-6">
        <EmptyState
          title="このタスクは見られなくなりました"
          description="削除されたか、見られないプロジェクトへ移されました"
          action={
            <a href={href} onClick={(e) => spaClick(e, onNavigate)} className="text-ui text-accent-hover">
              一覧へ戻る
            </a>
          }
        />
      </div>
    );
  }
  if (task === undefined) {
    if (result.error === null) {
      return (
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      );
    }
    return (
      <ErrorState message="タスクを読み込めませんでした" onRetry={result.refetch} retrying={result.isFetching} />
    );
  }
  // 別のタスクへ移ったら入力中の値を持ち越さない(移動では ID が同じなので残る)
  return <TaskDetail key={task.id} workspaceId={workspaceId} task={task} onNavigate={onNavigate} compact={compact} />;
}

function cloneFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return "タスクを複製する権限がありません";
  return "タスクを複製できませんでした。時間をおいてもう一度試してください";
}

function deleteFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) {
    return "子タスクのあるタスクは削除できません。先に子タスクを削除してください";
  }
  if (error instanceof ApiError && error.status === 403) return "このタスクを削除する権限がありません";
  return "タスクを削除できませんでした。時間をおいてもう一度試してください";
}

function TaskDetail({
  workspaceId,
  task,
  onNavigate,
  compact,
}: {
  workspaceId: string;
  task: TaskWithBody;
  onNavigate: (href: string) => void;
  compact: boolean;
}) {
  // 表示に要る定義とプロジェクトのタスク。揃うまでは描かない(「不明なステータス」などを一瞬出さない)
  const queries = {
    projects: useProjects(workspaceId),
    statuses: useStatuses(workspaceId),
    members: useMembers(workspaceId),
    teams: useTeams(workspaceId),
    labels: useLabels(workspaceId),
    // 見ている間にタスクが別のプロジェクトへ移っても、取り直す間は前の値で描き続ける(入力中の値を捨てない)
    milestones: useMilestones(workspaceId, task.projectId, { keepPrevious: true }),
    properties: useProjectProperties(workspaceId, task.projectId, { keepPrevious: true }),
    tasks: useTasks(workspaceId, task.projectId, { keepPrevious: true }),
  };
  // 削除済みのサービスアカウントの名前のためだけなので、読み込みは待つが、失敗してもタスクは描く
  const serviceAccounts = useServiceAccounts(workspaceId);
  const all = Object.values(queries);
  // 前の値がある取り直しの失敗では描き続ける(入力中のタイトル・本文・コメントを消さない)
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
  const { projects, statuses, members, teams, labels, milestones, properties, tasks } = queries;
  if (
    projects.data === undefined ||
    statuses.data === undefined ||
    members.data === undefined ||
    serviceAccounts.isPending ||
    teams.data === undefined ||
    labels.data === undefined ||
    milestones.data === undefined ||
    properties.data === undefined ||
    tasks.data === undefined
  ) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  return (
    <TaskView
      workspaceId={workspaceId}
      task={task}
      onNavigate={onNavigate}
      compact={compact}
      project={projects.data.find((p) => p.id === task.projectId)}
      statuses={statuses.data}
      members={members.data}
      actors={withDeletedServiceAccounts(members.data, serviceAccounts.data ?? [])}
      teams={teams.data}
      labels={labels.data}
      milestones={milestones.data}
      properties={visibleProperties(properties.data)}
      tasks={tasks.data}
    />
  );
}

function TaskView({
  workspaceId,
  task,
  onNavigate,
  compact,
  project,
  statuses,
  members,
  actors,
  teams,
  labels,
  milestones,
  properties,
  tasks,
}: {
  workspaceId: string;
  task: TaskWithBody;
  onNavigate: (href: string) => void;
  compact: boolean;
  project: Project | undefined;
  statuses: Status[];
  members: Member[];
  // 名前を出すためのメンバー(削除済みのサービスアカウントも含む)。候補には members を使う
  actors: Member[];
  teams: Team[];
  labels: Label[];
  milestones: Milestone[];
  properties: Property[];
  tasks: Task[];
}) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  // 1 列のときはプロパティを本文の流れに入れる。受信箱のプレビューはタイトルの直後、スマホは本文の直後(添付の前)
  const narrow = useIsNarrow();
  const propertiesInline = compact || narrow;
  // タイトル・本文・プロパティで mutation を分ける。mutate ごとの onSuccess は同じ mutation の最後の呼び出しの分しか
  // 呼ばれないので、本文の保存の応答前にプロパティを変えても本文が表示に戻るように。保存中の表示も混ざらない
  const update = useUpdateTask(workspaceId);
  const titleUpdate = useUpdateTask(workspaceId);
  const bodyUpdate = useUpdateTask(workspaceId);
  const activitiesQuery = useActivities(workspaceId, task.id);
  const activities = activitiesQuery.data;
  const subscription = useSubscription(workspaceId, task.id);
  // 履歴・コメントの行為者のルールの名前(読み込みを待たずに描き、揃ったら名前に変わる)。
  // コメントは ActivitySection と同じクエリ(キャッシュを共有する)
  const comments = useComments(workspaceId, task.id).data;
  const ruleName = useRuleNames(workspaceId, task.projectId, [
    ...(activities ?? []).flatMap((a) => (a.actor.kind === "rule" && a.actor.ruleId !== undefined ? [a.actor.ruleId] : [])),
    ...(comments ?? []).flatMap((c) => (c.ruleId !== undefined ? [c.ruleId] : [])),
  ]);
  const [moving, setMoving] = useState(false);
  const [deleting, setDeleting] = useState(false);
  // 開いている紐づけのダイアログ(関連は選んだ種類)
  const [linking, setLinking] = useState<"child" | "parent" | "duplicate" | "pull-request" | RelationChoice | null>(null);
  const closeLinking = () => setLinking(null);
  const github = useGithubIntegration(workspaceId).data;

  // タスクの作成・編集・削除・移動は owner と participant(読み込み中は出さない)
  const canEdit = project?.myRole === "owner" || project?.myRole === "participant";
  const parent = task.parentId === undefined ? undefined : tasks.find((t) => t.id === task.parentId);
  const listHref = projectTasksHref(workspaceId, task.projectId);
  const patch = (p: TaskUpdateInput) => update.mutate({ task, patch: p });

  const remove = useMutation({
    mutationFn: async () => {
      await api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}", {
        params: { path: { workspaceId, taskId: task.id } },
      });
    },
    onSuccess: () => {
      // 先に画面を離れる(取り直しの 404 で「見られなくなりました」を一瞬出さない)
      onNavigate(listHref);
      queryClient.removeQueries({ queryKey: ["task", workspaceId, task.id] });
      void queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, task.projectId] });
      void queryClient.invalidateQueries({ queryKey: ["my-tasks", workspaceId] });
    },
    onError: (error) => showNotice(deleteFailedMessage(error)),
  });

  // 複製(POST /clone)。成功したら複製のタスクへ移る
  const clone = useMutation({
    mutationFn: async () => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/clone", {
        params: { path: { workspaceId, taskId: task.id } },
      });
      if (data === undefined) throw new Error("empty task response");
      return data;
    },
    onSuccess: (cloned) => {
      queryClient.setQueryData(["task", workspaceId, cloned.id], cloned);
      void queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, cloned.projectId] });
      void queryClient.invalidateQueries({ queryKey: ["relations", workspaceId, task.id] });
      void queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, task.id] });
      void queryClient.invalidateQueries({ queryKey: ["my-tasks", workspaceId] });
      onNavigate(`/w/${workspaceId}/tasks/${cloned.key}`);
    },
    onError: (error) => showNotice(cloneFailedMessage(error)),
  });

  // 親子は 1 段だけ。子タスクは子を、子を持つタスクは親を持てない
  const parentIds = new Set(tasks.map((t) => t.parentId));
  const parentCandidates = tasks
    .filter((t) => t.id !== task.id && t.id !== task.parentId && t.parentId === undefined)
    .sort(compareKey);
  // 別の親の子は黙って付け替えないよう出さない(子の側の「親タスクを変更」で変える)
  const childCandidates = parentCandidates.filter((t) => !parentIds.has(t.id));
  // 重複元を選ぶと、ステータスも重複扱いに変える(すでに重複扱いならそのまま)
  const duplicateStatuses = statuses.filter((s) => s.duplicate).sort((a, b) => a.position - b.position);
  const duplicateStatus = duplicateStatuses.find((s) => s.id === task.statusId) ?? duplicateStatuses.at(0);

  const actions: MenuItem[] = [
    ...(task.parentId === undefined
      ? [{ label: "既存のタスクを子タスクにする", onSelect: () => setLinking("child") }]
      : []),
    ...(parentIds.has(task.id)
      ? []
      : [
          {
            label: task.parentId === undefined ? "親タスクを設定" : "親タスクを変更",
            onSelect: () => setLinking("parent"),
          },
        ]),
    ...(task.parentId === undefined ? [] : [{ label: "親タスクから外す", onSelect: () => patch({ parentId: null }) }]),
    {
      label: "関連を追加",
      items: [
        ...relationChoices.map((c) => ({ label: c.label, onSelect: () => setLinking(c) })),
        ...(duplicateStatus ? [{ label: "重複元", onSelect: () => setLinking("duplicate") }] : []),
      ],
    },
    ...(github?.enabled === true && github.app !== undefined
      ? [{ label: "PR を紐づける", onSelect: () => setLinking("pull-request") }]
      : []),
    "separator",
    { label: "複製", onSelect: () => !clone.isPending && clone.mutate() },
    // 子タスクだけは移せない(親と一緒に移る)
    ...(task.parentId === undefined ? [{ label: "別のプロジェクトへ移す", onSelect: () => setMoving(true) }] : []),
    { label: "削除", danger: true, onSelect: () => setDeleting(true) },
  ];

  const propertiesPanel = (
    <PropertiesPanel
      workspaceId={workspaceId}
      task={task}
      canEdit={canEdit}
      statuses={statuses}
      members={members}
      actors={actors}
      teams={teams}
      labels={labels}
      milestones={milestones}
      properties={properties}
      activities={activities}
      ruleName={ruleName}
      onPatch={patch}
      subscribed={subscription.query.data}
      onToggleSubscription={(subscribe) => subscription.toggle.mutate(subscribe)}
      subscriptionPending={subscription.toggle.isPending}
    />
  );

  return (
    <div className={cx("flex min-h-full flex-col bg-surface", !compact && "min-[840px]:flex-row")}>
      <div
        className={cx(
          "flex min-w-0 flex-1 flex-col gap-5 px-4 pt-4 pb-8",
          !compact && "min-[840px]:border-r min-[840px]:border-line min-[840px]:px-7",
        )}
      >
        <div className="flex flex-wrap items-center gap-1.5 text-xs text-ink-sub">
          <a href={listHref} onClick={(e) => spaClick(e, onNavigate)} className="text-ink-sub">
            {project?.name ?? "プロジェクト"}
          </a>
          <span aria-hidden="true">/</span>
          {parent && (
            <>
              <a
                href={`/w/${workspaceId}/tasks/${parent.key}`}
                onClick={(e) => spaClick(e, onNavigate)}
                className="text-ink-sub tabular-nums"
              >
                {parent.key}
              </a>
              <span aria-hidden="true">/</span>
            </>
          )}
          <span className="text-ink tabular-nums">{task.key}</span>
          <CopyKeyButtons taskKey={task.key} title={task.title} />
          <span className="flex-1" />
          {compact ? (
            <a
              href={`/w/${workspaceId}/tasks/${task.key}`}
              onClick={(e) => spaClick(e, onNavigate)}
              className="text-ui text-accent-hover"
            >
              タスクを開く
            </a>
          ) : canEdit && (
            <Menu
              trigger={
                <IconButton
                  size="sm"
                  label="その他の操作"
                  className="max-[839px]:size-11"
                  icon={<MoreHorizontal aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                />
              }
              items={actions}
            />
          )}
        </div>

        <div className="flex flex-col gap-1">
          <TitleEditor
            title={task.title}
            level={compact ? 2 : 1}
            canEdit={canEdit}
            onSave={(title, done, failed) =>
              titleUpdate.mutate({ task, patch: { title } }, { onSuccess: done, onError: failed })
            }
          />
          {parent && (
            <ParentLink
              href={`/w/${workspaceId}/tasks/${parent.key}`}
              parent={parent}
              status={statuses.find((s) => s.id === parent.statusId)}
              onNavigate={onNavigate}
            />
          )}
        </div>
        {compact && <div className="-mx-4 border-y border-line">{propertiesPanel}</div>}
        <BodyEditor
          workspaceId={workspaceId}
          projectId={task.projectId}
          taskId={task.id}
          body={task.body}
          canEdit={canEdit}
          saving={bodyUpdate.isPending}
          onSave={(body, done) => bodyUpdate.mutate({ task, patch: { body } }, { onSuccess: done })}
        />
        {!compact && narrow && <div className="-mx-4 border-y border-line">{propertiesPanel}</div>}
        {task.issue !== undefined && (
          <p className="m-0 flex flex-wrap items-baseline gap-x-2 text-xs text-ink-sub">
            <a href={task.issue.url} target="_blank" rel="noreferrer" className="tabular-nums">
              {task.issue.repositoryFullName}#{task.issue.number}
            </a>
            GitHub の Issue から取り込んだタスクです。本文は外部の人が書いた文なので、読んでからエージェントをメンションしてください
          </p>
        )}
        {/* 見本・設計書に添付の一覧の置き場所は無いので、本文の下(子タスクの前)に置く */}
        {!compact && <AttachmentList workspaceId={workspaceId} taskId={task.id} canEdit={canEdit} />}
        {/* 子タスクは 2 段まで。子タスクの詳細には子タスクの欄を出さない */}
        {!compact && task.parentId === undefined && (
          <ChildrenSection
            workspaceId={workspaceId}
            task={task}
            tasks={tasks}
            statuses={statuses}
            members={members}
            teams={teams}
            canEdit={canEdit}
            onNavigate={onNavigate}
          />
        )}
        {!compact && <PullRequestsSection workspaceId={workspaceId} task={task} canEdit={canEdit} />}
        {!compact && (
          <RelationsSection
            workspaceId={workspaceId}
            task={task}
            statuses={statuses}
            members={members}
            teams={teams}
            canEdit={canEdit}
            onNavigate={onNavigate}
          />
        )}
        <ActivitySection
          workspaceId={workspaceId}
          task={task}
          activitiesQuery={activitiesQuery}
          lookups={{ members: actors, teams, statuses, labels, milestones, properties, ruleName }}
          canComment={canEdit}
          onNavigate={onNavigate}
        />
        {canEdit && <CommentInputSection workspaceId={workspaceId} task={task} />}
      </div>
      {!propertiesInline && (
        <div className="shrink-0 border-t border-line min-[840px]:w-80 min-[840px]:border-t-0">{propertiesPanel}</div>
      )}

      <MoveTaskDialog workspaceId={workspaceId} task={task} open={moving} onOpenChange={setMoving} />
      {linking === "child" ? (
        <LinkTaskDialog
          title="既存のタスクを子タスクにする"
          placeholder="子タスクにするタスクを探す…"
          candidates={childCandidates}
          statuses={statuses}
          onClose={closeLinking}
          onSelect={(child) => update.mutate({ task: child, patch: { parentId: task.id } })}
        />
      ) : linking === "parent" ? (
        <LinkTaskDialog
          title="親タスクを選ぶ"
          placeholder="親タスクを探す…"
          candidates={parentCandidates}
          statuses={statuses}
          onClose={closeLinking}
          onSelect={(next) => patch({ parentId: next.id })}
        />
      ) : linking === "duplicate" ? (
        duplicateStatus && (
          <DuplicateOfDialog
            workspaceId={workspaceId}
            task={task}
            open
            onOpenChange={closeLinking}
            onSelect={(duplicateOf) => {
              patch(statusChangePatch(duplicateStatus, duplicateOf));
              closeLinking();
            }}
          />
        )
      ) : linking === "pull-request" ? (
        <LinkPullRequestDialog workspaceId={workspaceId} task={task} onClose={closeLinking} />
      ) : (
        linking && (
          <AddRelationDialog workspaceId={workspaceId} taskId={task.id} choice={linking} onClose={closeLinking} />
        )
      )}
      <Dialog
        open={deleting}
        onOpenChange={setDeleting}
        title="タスクを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(false)}>
              キャンセル
            </Button>
            <Button variant="danger" loading={remove.isPending} onClick={() => remove.mutate()}>
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          {task.key}「{task.title}」を削除します。コメント・関連・履歴も消え、元に戻せません。
        </p>
      </Dialog>
    </div>
  );
}

// タイトルの下の親タスク。変更・外しは「その他の操作」から行う
function ParentLink({
  href,
  parent,
  status,
  onNavigate,
}: {
  href: string;
  parent: Task;
  status: Status | undefined;
  onNavigate: (href: string) => void;
}) {
  return (
    <a
      href={href}
      onClick={(e) => spaClick(e, onNavigate)}
      className="flex min-h-11 max-w-full min-w-0 items-center gap-2 self-start text-ink min-[840px]:min-h-7"
    >
      <span className="sr-only">親タスク</span>
      {status && <StatusIcon category={status.category} color={status.color} size={14} />}
      <span className="shrink-0 text-ink-sub tabular-nums">{parent.key}</span>
      <span className="truncate font-medium">{parent.title}</span>
    </a>
  );
}

// 変換確定の Enter(Safari は isComposing が偽で keyCode 229)
const composing = (e: KeyboardEvent) => e.nativeEvent.isComposing || e.keyCode === 229;

// タイトル。編集中の文字は手元に持ち(取り直しで消さない)、Enter か離れたときに送る。Esc でやめる。
// 保存に成功したら表示に戻し、失敗したら打った文字を残す(本文と同じ)
function TitleEditor({
  title,
  level,
  canEdit,
  onSave,
}: {
  title: string;
  // 受信箱のプレビューでは画面の見出し(受信箱)の下なので h2
  level: 1 | 2;
  canEdit: boolean;
  onSave: (title: string, done: () => void, failed: () => void) => void;
}) {
  const Heading = level === 1 ? "h1" : "h2";
  const [draft, setDraft] = useState<string | null>(null);
  // Enter・Esc で閉じた後、入力欄が外れるときの blur で二度送らない(ブラウザによっては外れるときにも blur が来る)
  const closed = useRef(false);
  const start = () => {
    closed.current = false;
    setDraft(title);
  };
  const close = (send: boolean) => {
    if (draft === null || closed.current) return;
    closed.current = true;
    const next = draft.trim();
    if (!send || next === "" || next === title) {
      setDraft(null);
      return;
    }
    onSave(
      next,
      () => setDraft(null),
      () => {
        // 打ち直してもう一度送れるようにする
        closed.current = false;
      },
    );
  };

  if (draft !== null) {
    return (
      <TextField
        label="タイトル"
        hideLabel
        autoFocus
        value={draft}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={() => close(true)}
        onKeyDown={(e) => {
          if (composing(e)) return;
          if (e.key === "Enter") {
            e.preventDefault();
            close(true);
          } else if (e.key === "Escape") {
            close(false);
          }
        }}
        className="h-10 text-lg font-semibold"
      />
    );
  }
  return (
    <div className="flex items-start gap-2">
      <Heading className="m-0 min-w-0 flex-1 text-2xl leading-snug font-semibold break-words">{title}</Heading>
      {canEdit && (
        <IconButton
          size="sm"
          label="タイトルを編集"
          onClick={start}
          icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
        />
      )}
    </div>
  );
}

// 本文。表示(Markdown)と編集(BodyEditForm)を切り替える。編集中の文字は編集の側で持ち、保存して取り直した後に表示へ戻す
function BodyEditor({
  workspaceId,
  projectId,
  taskId,
  body,
  canEdit,
  saving,
  onSave,
}: {
  workspaceId: string;
  projectId: string;
  taskId: string;
  body: string;
  canEdit: boolean;
  saving: boolean;
  onSave: (body: string, done: () => void) => void;
}) {
  const [editing, setEditing] = useState(false);

  return (
    <section aria-label="本文" className="flex flex-col gap-2">
      {!editing ? (
        <div className="flex items-start gap-2">
          <div className="min-w-0 flex-1">
            {body.trim() === "" ? (
              <p className="m-0 text-sm text-ink-sub">本文はまだありません</p>
            ) : (
              <Markdown
                source={body}
                workspaceId={workspaceId}
                attachmentLink={AttachmentLink}
                attachmentImage={AttachmentImage}
              />
            )}
          </div>
          {canEdit && (
            <IconButton
              size="sm"
              label="本文を編集"
              onClick={() => setEditing(true)}
              icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
            />
          )}
        </div>
      ) : (
        <BodyEditForm
          workspaceId={workspaceId}
          projectId={projectId}
          taskId={taskId}
          body={body}
          saving={saving}
          onSave={onSave}
          onClose={() => setEditing(false)}
        />
      )}
    </section>
  );
}

// 本文の編集欄。編集を始めるたびに作り直し、そのときの本文を初めの文字にする。@ で caret の位置にメンションの候補を出す。
// ファイルは「ファイルを添付」・貼り付け・ドロップで添付し、caret の位置に attachment: のリンクを差し込む
function BodyEditForm({
  workspaceId,
  projectId,
  taskId,
  body,
  saving,
  onSave,
  onClose,
}: {
  workspaceId: string;
  projectId: string;
  taskId: string;
  body: string;
  saving: boolean;
  onSave: (body: string, done: () => void) => void;
  onClose: () => void;
}) {
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const mention = useMentionInput({ workspaceId, projectId, areaRef, initialSource: body });
  const attach = useAttachmentInput({ workspaceId, taskId, areaRef, setText: mention.setDraft });
  // 初めの本文を名前に直すまでは添付しない(差し込んだリンクを直す変換で消さないように)
  const loading = mention.loading;

  return (
    <>
      <div className="relative">
        <TextArea
          ref={areaRef}
          label="本文"
          hideLabel
          autoFocus
          rows={10}
          value={mention.draft}
          readOnly={loading}
          onChange={mention.onChange}
          onSelect={mention.onSelect}
          onKeyDown={mention.onKeyDown}
          onPaste={loading ? undefined : attach.onPaste}
          onDragOver={attach.onDragOver}
          onDrop={loading ? (e) => e.preventDefault() : attach.onDrop}
          hint="Markdown が使えます。@ でメンション。ファイルは貼り付け・ドロップでも添付できます"
        />
        {mention.overlay}
      </div>
      <div className="flex items-center justify-end gap-2">
        <AttachFileButton onFiles={attach.addFiles} uploading={attach.uploading} disabled={loading} />
        <span className="flex-1" />
        <Button variant="secondary" size="sm" onClick={onClose}>
          キャンセル
        </Button>
        <Button
          variant="primary"
          size="sm"
          loading={saving}
          // 添付を送っている間は保存しない(リンクを差し込む前の本文を保存しないように)
          disabled={attach.uploading}
          onClick={() => {
            const next = mention.source();
            if (next === body) onClose();
            else onSave(next, onClose);
          }}
        >
          保存
        </Button>
      </div>
    </>
  );
}

// 古いページが残っているときの読み足し(残っていなければ undefined)
function olderOf<T extends { id: string }>(query: UseInfiniteQueryResult<T[]>): Older | undefined {
  if (!query.hasNextPage) return undefined;
  return {
    // 取り直しの途中も押せなくする(押しても読み足しが始まらないため)
    loading: query.isFetching,
    failed: query.isFetchNextPageError,
    onLoad: () => void loadOlder(query),
  };
}

// アクティビティ(履歴とコメントを時刻の順に混ぜたもの)
function ActivitySection({
  workspaceId,
  task,
  activitiesQuery,
  lookups,
  canComment,
  onNavigate,
}: {
  workspaceId: string;
  task: Task;
  activitiesQuery: UseInfiniteQueryResult<Activity[]>;
  lookups: ActivityLookups;
  canComment: boolean;
  onNavigate: (href: string) => void;
}) {
  const headingId = useId();
  const commentsQuery = useComments(workspaceId, task.id);
  const comments = commentsQuery.data;
  const activities = activitiesQuery.data;
  // run は付け足し。読み込めなくても履歴とコメントは出す
  const runs = useAgentRuns(workspaceId, task.id).data;
  // 自動レビューの流れの知らせも付け足し。run と同じく、タスクを開いている間だけ取る
  const flows = useReviewFlows(workspaceId, task.id).data;
  // 行数の上限は、大きすぎて外した PR があるときだけ読む
  const tooLarge = flows?.[0]?.pullRequests.some((p) => p.dropReason === "too_large") ?? false;
  const maxLines = useAgentReviewSettings(workspaceId, tooLarge).data?.maxLines;
  // 前の値の無いまま失敗した取得(履歴かコメント)。再試行はその取得だけをやり直す
  const failed = [activitiesQuery, commentsQuery].filter((q) => q.data === undefined && q.isError);
  // 自分のコメントにだけ編集・削除を出す
  const meId = useSession().data?.id;
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3">
      <h2 id={headingId} className="m-0 text-ui font-semibold">
        アクティビティ
      </h2>
      {failed.length > 0 ? (
        <ErrorState
          message="アクティビティを読み込めませんでした"
          onRetry={() => failed.forEach((q) => void q.refetch())}
          retrying={failed.some((q) => q.isFetching)}
        />
      ) : activities === undefined || comments === undefined ? (
        <Spinner />
      ) : (
        <ActivityFeed
          workspaceId={workspaceId}
          projectId={task.projectId}
          taskId={task.id}
          activities={activities}
          comments={comments}
          olderComments={olderOf(commentsQuery)}
          olderActivities={olderOf(activitiesQuery)}
          runs={runs}
          flows={flows}
          maxLines={maxLines}
          lookups={lookups}
          meId={meId}
          canComment={canComment}
          onNavigate={onNavigate}
        />
      )}
    </section>
  );
}

// 新しいコメントの入力(コメントできる owner・participant だけ)。返信・編集とは別の mutation で送る
function CommentInputSection({ workspaceId, task }: { workspaceId: string; task: Task }) {
  const create = useCreateComment(workspaceId, task.id);
  const me = useSession().data;
  return (
    <section aria-label="コメント入力" className="flex gap-2.5">
      <Avatar kind="user" name={me?.displayName ?? ""} size="lg" />
      <CommentComposer
        workspaceId={workspaceId}
        projectId={task.projectId}
        taskId={task.id}
        label="コメント"
        submitLabel="送信"
        agentOptions
        onSubmit={(body, agentOptions) => create.mutateAsync({ body, agentOptions })}
      />
    </section>
  );
}
