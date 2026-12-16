import { useRef, useState } from "react";
import { Button } from "../../ui/Button";
import type { AgentRunQuestion } from "./useAgentRuns";
import { useCreateComment } from "./useTask";

// エージェントの質問のコメントの下に出す、答えの選択肢のボタン。押すと選択肢の文をそのまま本文にした、質問への返信を送る。
// 答えたあと(待っていない)も選択肢は残すが押せない。返信の入力欄からも答えられる

type Props = {
  workspaceId: string;
  taskId: string;
  question: AgentRunQuestion;
  // コメントできる(owner・participant)
  canComment: boolean;
};

export function QuestionOptions({ workspaceId, taskId, question, canComment }: Props) {
  const create = useCreateComment(workspaceId, taskId);
  // 送った後は、run の一覧を取り直して waiting が false になるまで押せないままにする。
  // 同じ tick の 2 回目のクリックは state がまだ変わらないので、ref でも止める。失敗したら両方戻す(通知は useCreateComment が出す)
  const sending = useRef(false);
  const [sent, setSent] = useState(false);
  const { waiting, options } = question;
  const disabled = !canComment || !waiting || sent;

  const answer = (text: string) => {
    if (sending.current) return;
    sending.current = true;
    setSent(true);
    create.mutate(
      { body: text, parentId: question.commentId },
      {
        onError: () => {
          sending.current = false;
          setSent(false);
        },
      },
    );
  };

  const note = waiting && canComment;
  if (options.length === 0 && !note) return null;
  return (
    <div className="flex flex-col gap-1.5">
      {options.length > 0 && (
        <div role="group" aria-label="答えの選択肢" className="flex flex-wrap gap-2">
          {options.map((text) => (
            <Button
              key={text}
              variant="secondary"
              disabled={disabled}
              onClick={() => answer(text)}
              className="h-auto min-h-8 max-w-full py-1 text-left whitespace-normal!"
            >
              {text}
            </Button>
          ))}
        </div>
      )}
      {note && <p className="m-0 text-xs text-ink-sub">返信で答えることもできます</p>}
    </div>
  );
}
