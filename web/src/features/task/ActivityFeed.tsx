import { Circle } from "lucide-react";
import { useState } from "react";
import { Button } from "../../ui/Button";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { dateTimeText } from "../tasks/dates";
import { activityText, type ActivityLookups } from "./activity";
import { awaitsApproval } from "./agentRunText";
import { AgentRunCard } from "./AgentRunCard";
import { CommentBubble, commentAnchorId } from "./CommentBubble";
import { CommentComposer } from "./CommentComposer";
import { QuestionOptions } from "./QuestionOptions";
import { ReviewFlowNotice } from "./ReviewFlowNotice";
import { SplitProposal } from "./SplitProposal";
import type { AgentRun, AgentRunQuestion } from "./useAgentRuns";
import type { ReviewFlow } from "./useReviewFlows";
import { actorLabel, actorName, commentAuthorName, useCreateComment, type Activity, type Comment } from "./useTask";

// タスク詳細のアクティビティ(デザイン §8.5): 履歴の行とコメントを時刻の順に混ぜる。
// 履歴は吹き出しにしない 1 行、コメントは吹き出し。返信(スレッドは 1 段)は根のコメントの下に字下げして作成順に並べる

type Older = { loading: boolean; failed: boolean; onLoad: () => void };

type Props = {
  workspaceId: string;
  projectId: string;
  taskId: string;
  activities: Activity[];
  comments: Comment[];
  // comments より古いコメントが残っているときの読み足し(無ければ残っていない)
  older?: Older;
  // エージェントの run(無ければ空)
  runs?: AgentRun[];
  // 自動レビューの流れ(新しい順。無ければ空)と、行数の上限(大きすぎて外した理由に添える)
  flows?: ReviewFlow[];
  maxLines?: number;
  lookups: ActivityLookups;
  // ログイン中の利用者の ID(自分のコメントにだけ編集・削除を出す)
  meId: string | undefined;
  // コメントできる(owner・participant)
  canComment: boolean;
  onNavigate: (href: string) => void;
};

function OlderCommentsButton({ older }: { older: Older }) {
  return (
    <>
      {older.failed && <p className="m-0 text-xs text-danger-ink">古いコメントを読み込めませんでした</p>}
      <Button
        variant="secondary"
        size="sm"
        className="min-h-11 min-[840px]:min-h-0"
        loading={older.loading}
        onClick={older.onLoad}
      >
        {older.loading ? "コメントを読み込み中…" : "古いコメントをさらに読む"}
      </Button>
    </>
  );
}

// run の質問と、その run の ID
type RunQuestion = { runId: string; question: AgentRunQuestion };

// 時刻は Date.parse で比べる(小数部の桁が違う ISO の文字列は文字の順と時刻の順が食い違う)
const time = (iso: string) => Date.parse(iso);

type Item =
  | { type: "activity"; at: number; activity: Activity }
  | { type: "thread"; at: number; root: Comment }
  | { type: "run"; at: number; run: AgentRun };

type Filter = "all" | "comments" | "history";

const filterItems: { value: Filter; label: string }[] = [
  { value: "all", label: "すべて" },
  { value: "comments", label: "コメント" },
  { value: "history", label: "履歴" },
];

const emptyText: Record<Filter, string> = {
  all: "まだアクティビティはありません",
  comments: "まだコメントはありません",
  history: "まだ履歴はありません",
};

export function ActivityFeed({
  workspaceId,
  projectId,
  taskId,
  activities,
  comments,
  older,
  runs = [],
  flows = [],
  maxLines,
  lookups,
  meId,
  canComment,
  onNavigate,
}: Props) {
  const [filter, setFilter] = useState<Filter>("all");
  const ids = new Set(comments.map((c) => c.id));
  // 根の見つからない返信は根として出す(見えなくなった根の下に隠さない)
  const isRoot = (c: Comment) => c.parentId === undefined || !ids.has(c.parentId);
  const repliesOf = (rootId: string) =>
    comments.filter((c) => !isRoot(c) && c.parentId === rootId).sort((a, b) => time(a.createdAt) - time(b.createdAt));

  // 質問のコメントの ID → 質問。選択肢(提案なら承認のボタン)はそのコメントの下に出す
  const questions = new Map<string, RunQuestion>(
    runs.flatMap((r) => r.questions.map((question) => [question.commentId, { runId: r.id, question }] as const)),
  );
  // 確認待ちの質問の吹き出しへスクロールする。コメントが今出ているとき(履歴の絞り込みでは出ない)だけ返す
  const showWaitingQuestion = (run: AgentRun) => {
    const id = run.questions.find((q) => q.waiting)?.commentId;
    if (filter === "history" || id === undefined || !ids.has(id)) return undefined;
    return () => document.getElementById(commentAnchorId(id))?.scrollIntoView?.({ block: "center" });
  };

  // 返信を待っている質問のコメントが、まだ読んでいない古いページにある
  const questionIsOlder = (run: AgentRun) =>
    run.state === "waiting_reply" && run.questions.some((q) => q.waiting && !ids.has(q.commentId));

  const items: Item[] = [
    ...activities.map((activity) => ({ type: "activity" as const, at: time(activity.at), activity })),
    ...comments.filter(isRoot).map((root) => ({ type: "thread" as const, at: time(root.createdAt), root })),
    ...runs.map((run) => ({ type: "run" as const, at: time(run.createdAt), run })),
  ]
    .filter((item) => filter === "all" || (filter === "comments") === (item.type === "thread"))
    .sort((a, b) => a.at - b.at);

  const list =
    items.length === 0 ? (
      <p className="m-0 text-ui text-ink-sub">{emptyText[filter]}</p>
    ) : (
    <ol aria-label="アクティビティ" className="m-0 flex list-none flex-col gap-3.5 p-0">
      {items.map((item) =>
        item.type === "run" ? (
          <li key={`run:${item.run.id}`}>
            <AgentRunCard
              workspaceId={workspaceId}
              taskId={taskId}
              run={item.run}
              requesterName={actorName({ kind: "user", id: item.run.requesterId }, lookups.members)}
              canEdit={canComment}
              onShowQuestion={showWaitingQuestion(item.run)}
            />
            {older !== undefined && filter !== "history" && questionIsOlder(item.run) && (
              <div className="mt-2 ml-10.5 flex flex-col items-start gap-1">
                <p className="m-0 text-xs text-ink-sub">
                  {awaitsApproval(item.run) ? "提案" : "質問"}は古いコメントにあります
                </p>
                <OlderCommentsButton older={older} />
              </div>
            )}
          </li>
        ) : item.type === "activity" ? (
          <li key={`activity:${item.activity.id}`} className="flex items-center gap-2 pl-1 text-xs text-ink-sub">
            <Circle aria-hidden="true" className="size-3 shrink-0" strokeWidth={2} />
            <span className="min-w-0">
              {`${actorLabel(item.activity.actor, lookups.members, lookups.ruleName)} が ${activityText(item.activity, lookups)}`}
            </span>
            <span className="ml-auto shrink-0 tabular-nums">{dateTimeText(item.activity.at)}</span>
          </li>
        ) : (
          <li key={`thread:${item.root.id}`}>
            <Thread
              workspaceId={workspaceId}
              projectId={projectId}
              taskId={taskId}
              root={item.root}
              replies={repliesOf(item.root.id)}
              questions={questions}
              members={lookups.members}
              ruleName={lookups.ruleName}
              meId={meId}
              canComment={canComment}
              onNavigate={onNavigate}
            />
          </li>
        ),
      )}
    </ol>
    );

  return (
    <div className="flex flex-col gap-3.5">
      <div>
        <SegmentedControl
          label="アクティビティの表示"
          items={filterItems}
          value={filter}
          onChange={(v) => setFilter(v as Filter)}
        />
      </div>
      {older !== undefined && filter !== "history" && (
        <div className="flex flex-col items-center gap-1">
          <OlderCommentsButton older={older} />
        </div>
      )}
      {list}
      <ReviewFlowNotice workspaceId={workspaceId} taskId={taskId} flows={flows} canEdit={canComment} maxLines={maxLines} />
    </div>
  );
}

function Thread({
  workspaceId,
  projectId,
  taskId,
  root,
  replies,
  questions,
  members,
  ruleName,
  meId,
  canComment,
  onNavigate,
}: {
  workspaceId: string;
  projectId: string;
  taskId: string;
  root: Comment;
  replies: Comment[];
  questions: Map<string, RunQuestion>;
  members: Props["lookups"]["members"];
  ruleName: Props["lookups"]["ruleName"];
  meId: string | undefined;
  canComment: boolean;
  onNavigate: (href: string) => void;
}) {
  const [replying, setReplying] = useState(false);
  const mine = (c: Comment) => c.author?.kind === "user" && c.author.id === meId;
  const bubble = (c: Comment) => {
    const asked = questions.get(c.id);
    const proposal = asked?.question.proposal;
    return (
      <CommentBubble
        workspaceId={workspaceId}
        projectId={projectId}
        taskId={taskId}
        comment={c}
        members={members}
        ruleName={ruleName}
        mine={mine(c)}
        canComment={canComment}
        // 返信への返信も根への返信にする(スレッドは 1 段)
        onReply={() => setReplying(true)}
      >
        {asked !== undefined &&
          (proposal !== undefined ? (
            <SplitProposal
              workspaceId={workspaceId}
              taskId={taskId}
              runId={asked.runId}
              question={{ ...asked.question, proposal }}
              members={members}
              canEdit={canComment}
              onNavigate={onNavigate}
            />
          ) : (
            <QuestionOptions workspaceId={workspaceId} taskId={taskId} question={asked.question} canComment={canComment} />
          ))}
      </CommentBubble>
    );
  };
  return (
    <div className="flex flex-col gap-2">
      {bubble(root)}
      {replies.length > 0 && (
        <ul
          aria-label={`${commentAuthorName(root, members, ruleName)} のコメントへの返信`}
          className="m-0 ml-10.5 flex list-none flex-col gap-2 p-0"
        >
          {replies.map((c) => (
            <li key={c.id}>{bubble(c)}</li>
          ))}
        </ul>
      )}
      {replying && (
        <div className="ml-10.5">
          <ReplyComposer
            workspaceId={workspaceId}
            projectId={projectId}
            taskId={taskId}
            rootId={root.id}
            onDone={() => setReplying(false)}
          />
        </div>
      )}
    </div>
  );
}

// 返信の入力。スレッドごとに自分の mutation を持つ(本文の入力・他のスレッドの返信と混ざらない)
function ReplyComposer({
  workspaceId,
  projectId,
  taskId,
  rootId,
  onDone,
}: {
  workspaceId: string;
  projectId: string;
  taskId: string;
  rootId: string;
  onDone: () => void;
}) {
  const create = useCreateComment(workspaceId, taskId);
  return (
    <CommentComposer
      workspaceId={workspaceId}
      projectId={projectId}
      taskId={taskId}
      label="返信"
      submitLabel="返信する"
      autoFocus
      agentOptions
      onSubmit={(body, agentOptions) => create.mutateAsync({ body, parentId: rootId, agentOptions }).then(onDone)}
      onCancel={onDone}
    />
  );
}
