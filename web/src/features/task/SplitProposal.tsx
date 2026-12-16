import { ChevronDown, ChevronRight } from "lucide-react";
import { useRef, useState } from "react";
import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import type { Member } from "../workspace/useMembers";
import { AttachmentImage } from "./AttachmentImage";
import { AttachmentLink } from "./AttachmentLink";
import { Markdown } from "./markdown";
import { useApproveProposal, type AgentRunQuestion } from "./useAgentRuns";
import { actorName, isGone, useTask } from "./useTask";

// エージェントの、子タスクへの分割の提案のコメントの下に出すもの。待っている間は承認のボタン、承認の後は承認した人と
// できた子タスクへのリンク、承認されずに終わったらその旨。どの状態でも、提案の子タスクの一覧を出し、本文を開ける

export type ProposalQuestion = AgentRunQuestion & { proposal: NonNullable<AgentRunQuestion["proposal"]> };
type Subtask = ProposalQuestion["proposal"]["subtasks"][number];

type Props = {
  workspaceId: string;
  taskId: string;
  runId: string;
  question: ProposalQuestion;
  members: Member[];
  // 承認できる(owner・participant)
  canEdit: boolean;
  onNavigate: (href: string) => void;
};

export function SplitProposal({ workspaceId, taskId, runId, question, members, canEdit, onNavigate }: Props) {
  const approve = useApproveProposal(workspaceId, taskId);
  // 承認した後は、run の一覧を取り直して waiting が false になるまで押せないままにする。
  // 同じ tick の 2 回目のクリックは state がまだ変わらないので、ref でも止める。失敗したら両方戻す(通知は useApproveProposal が出す)
  const sending = useRef(false);
  const [sent, setSent] = useState(false);
  const [showBodies, setShowBodies] = useState(false);
  const { commentId, waiting, proposal } = question;

  const onApprove = () => {
    if (sending.current) return;
    sending.current = true;
    setSent(true);
    approve.mutate(
      { runId, commentId },
      {
        onError: () => {
          sending.current = false;
          setSent(false);
        },
      },
    );
  };

  return (
    <div className="flex flex-col items-start gap-2">
      {/* コメントの中の一覧は、モデルの書いた説明文の Markdown で崩せる。承認する人がこちらを見て決められるよう、
          保存された提案から文字のままで、折りたたまずに出す */}
      <ol aria-label="提案の子タスク" className="m-0 flex w-full list-none flex-col gap-1 p-0">
        {proposal.subtasks.map((s, i) => (
          <li key={i} className="text-ui break-words">
            {subtaskLine(s, i + 1)}
          </li>
        ))}
      </ol>
      {proposal.approvedBy !== undefined ? (
        <>
          <p className="m-0 text-xs text-ink-sub">
            {`${actorName({ kind: "user", id: proposal.approvedBy }, members)}が承認しました`}
          </p>
          <ul aria-label="できた子タスク" className="m-0 flex max-w-full list-none flex-col p-0">
            {proposal.createdTaskIds.map((id) => (
              <CreatedTaskLink key={id} workspaceId={workspaceId} taskId={id} onNavigate={onNavigate} />
            ))}
          </ul>
        </>
      ) : waiting ? (
        <>
          <Button
            variant="primary"
            loading={sent}
            disabled={!canEdit}
            onClick={onApprove}
            // スマホはタップ対象を 44px にする
            className="min-h-11 min-[840px]:min-h-0"
          >
            この分け方で作る
          </Button>
          {canEdit && <p className="m-0 text-xs text-ink-sub">直したい点は返信で伝えられます</p>}
        </>
      ) : (
        <p className="m-0 text-xs text-ink-sub">この提案は使われませんでした</p>
      )}
      <Button
        variant="ghost"
        size="sm"
        aria-expanded={showBodies}
        onClick={() => setShowBodies((v) => !v)}
        className="-ml-2.5 min-h-11 min-[840px]:min-h-0"
      >
        {showBodies ? (
          <ChevronDown aria-hidden="true" className="size-3.5" strokeWidth={2} />
        ) : (
          <ChevronRight aria-hidden="true" className="size-3.5" strokeWidth={2} />
        )}
        子タスクの本文を見る
      </Button>
      {showBodies && (
        <ol aria-label="子タスクの本文" className="m-0 flex w-full list-none flex-col gap-3 p-0">
          {proposal.subtasks.map((s, i) => (
            <li key={i} className="flex min-w-0 flex-col gap-1.5 rounded-card border border-line px-3 py-2.5">
              <p className="m-0 text-ui font-semibold break-words">{`${i + 1}. ${s.title}`}</p>
              <Markdown
                source={s.body}
                workspaceId={workspaceId}
                attachmentLink={AttachmentLink}
                attachmentImage={AttachmentImage}
              />
            </li>
          ))}
        </ol>
      )}
    </div>
  );
}

// 「2. 画面に出す(1 の後)」
function subtaskLine(s: Subtask, number: number): string {
  const order = s.after.length === 0 ? "" : `(${s.after.join("、")} の後)`;
  return `${number}. ${s.title}${order}`;
}

// 承認でできた子タスクへのリンク。読み込み中と、見られなくなった(404)ときは何も出さない
function CreatedTaskLink({
  workspaceId,
  taskId,
  onNavigate,
}: {
  workspaceId: string;
  taskId: string;
  onNavigate: (href: string) => void;
}) {
  const { data: task, error } = useTask(workspaceId, taskId);
  if (task === undefined || isGone(error)) return null;
  return (
    <li>
      <a
        href={`/w/${workspaceId}/tasks/${task.key}`}
        onClick={(e) => spaClick(e, onNavigate)}
        className="inline-flex min-h-11 items-center text-ui break-words text-accent-hover min-[840px]:min-h-0"
      >
        {`${task.key} ${task.title}`}
      </a>
    </li>
  );
}
