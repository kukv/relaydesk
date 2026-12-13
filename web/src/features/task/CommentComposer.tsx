import { useRef, useState, type KeyboardEvent } from "react";
import { Button } from "../../ui/Button";
import { CommentBox } from "../../ui/CommentBox";
import { Kbd } from "../../ui/Kbd";
import { AgentOptionsPanel } from "./AgentOptionsPanel";
import { useAgentOptions, type AgentMentionOption } from "./agentOptions";
import { AttachFileButton } from "./AttachmentList";
import { useAttachmentInput } from "./attachments";
import { composing, useMentionInput } from "./useMentionInput";

// コメントの入力欄(新しいコメント・返信・編集で共通)。@ で caret の位置にメンションの候補を出し、⌘Enter で送る。
// ファイルは「ファイルを添付」・貼り付け・ドロップでタスクに添付し、caret の位置に attachment: のリンクを差し込む。
// 入力中の文字はこの中の state だけで持つ(取り直しで消えない)。送れたら空にし、失敗したら残す。
// 送る処理(mutation)は呼ぶ側が持ち、使い道ごとに分ける(onSubmit は送れたら resolve、失敗したら reject)
// agentOptions を true にすると、メンションしたエージェントのこの依頼だけの設定欄を入力欄の下に出し、既定から変えた分を送る

type Props = {
  workspaceId: string;
  projectId: string;
  // 添付を足す先のタスク
  taskId: string;
  // 入力欄の名前(「コメント」「返信」「コメントを編集」)
  label: string;
  submitLabel: string;
  initialBody?: string;
  onSubmit: (body: string, agentOptions: AgentMentionOption[]) => Promise<unknown>;
  // 渡すと「キャンセル」と、候補が閉じているときの Esc で呼ぶ
  onCancel?: () => void;
  autoFocus?: boolean;
  // メンションしたエージェントの設定欄を出す(新しいコメント・返信。編集では出さない)
  agentOptions?: boolean;
};

export function CommentComposer({
  workspaceId,
  projectId,
  taskId,
  label,
  submitLabel,
  initialBody = "",
  onSubmit,
  onCancel,
  autoFocus,
  agentOptions = false,
}: Props) {
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const mention = useMentionInput({ workspaceId, projectId, areaRef, initialSource: initialBody });
  const draft = mention.draft;
  const options = useAgentOptions(workspaceId, taskId, agentOptions ? mention.mentionedAgents : []);
  // 初めの本文を名前に直すまでは添付しない(差し込んだリンクを直す変換で消さないように)
  const attach = useAttachmentInput({ workspaceId, taskId, areaRef, setText: mention.setDraft });

  // 添付を送っている間は送らない(送った後に空の入力欄へリンクが差し込まれないように)
  const canSend = draft.trim() !== "" && !sending && !attach.uploading;
  const submit = () => {
    // 送信中の ⌘Enter・クリックは送らない(描き直しを待たずに ref で止める)
    if (sendingRef.current || draft.trim() === "" || attach.uploading) return;
    sendingRef.current = true;
    setSending(true);
    onSubmit(mention.source(), options.toSend())
      .then(
        () => {
          mention.reset();
          options.reset();
        },
        // 失敗の通知は送る側(mutation)が出す。入力は残す
        () => {},
      )
      .finally(() => {
        sendingRef.current = false;
        setSending(false);
      });
  };

  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>) => {
    if (composing(e) || mention.onKeyDown(e)) return;
    if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      submit();
      return;
    }
    // 候補を閉じた Esc(Radix が先に受けて defaultPrevented にする)ではやめない
    if (e.key === "Escape" && onCancel !== undefined && !e.defaultPrevented) {
      e.preventDefault();
      onCancel();
    }
  };

  return (
    <CommentBox
      ref={areaRef}
      label={label}
      value={draft}
      readOnly={sending || mention.loading}
      autoFocus={autoFocus}
      placeholder="コメントを書く"
      onChange={mention.onChange}
      onSelect={mention.onSelect}
      onKeyDown={onKeyDown}
      onPaste={mention.loading ? undefined : attach.onPaste}
      onDragOver={attach.onDragOver}
      onDrop={mention.loading ? (e) => e.preventDefault() : attach.onDrop}
      tools={<AttachFileButton onFiles={attach.addFiles} uploading={attach.uploading} disabled={mention.loading} />}
      hint="Markdown · @ でメンション"
      overlay={mention.overlay}
      footer={<AgentOptionsPanel rows={options.rows} onChange={options.onChange} onReset={options.onReset} />}
      actions={
        <>
          {/* タッチでは使えないので狭い幅では出さない */}
          <span aria-hidden="true" className="flex items-center gap-0.5 max-[839px]:hidden">
            <Kbd>⌘</Kbd>
            <Kbd>Enter</Kbd>
          </span>
          {onCancel !== undefined && (
            <Button variant="ghost" size="sm" onClick={onCancel}>
              キャンセル
            </Button>
          )}
          <Button
            variant="primary"
            size="sm"
            loading={sending}
            disabled={!canSend}
            aria-keyshortcuts="Meta+Enter"
            onClick={submit}
          >
            {submitLabel}
          </Button>
        </>
      }
    />
  );
}
