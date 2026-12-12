import { useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { caretPosition, type CaretPosition } from "../../ui/caret";
import { CommentBox } from "../../ui/CommentBox";
import { Kbd } from "../../ui/Kbd";
import { Picker, type PickerHandle } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { AttachFileButton } from "./AttachmentList";
import { useAttachmentInput } from "./attachments";
import {
  insertMention,
  mentionCandidateList,
  mentionQueryAt,
  useMentionCandidates,
  toSourceText,
  type MentionCandidate,
} from "./mentions";

// コメントの入力欄(新しいコメント・返信・編集で共通)。@ で caret の位置にメンションの候補を出し、⌘Enter で送る。
// ファイルは「ファイルを添付」・貼り付け・ドロップでタスクに添付し、caret の位置に attachment: のリンクを差し込む。
// 入力中の文字はこの中の state だけで持つ(取り直しで消えない)。送れたら空にし、失敗したら残す。
// 送る処理(mutation)は呼ぶ側が持ち、使い道ごとに分ける(onSubmit は送れたら resolve、失敗したら reject)

type Props = {
  workspaceId: string;
  projectId: string;
  // 添付を足す先のタスク
  taskId: string;
  // 入力欄の名前(「コメント」「返信」「コメントを編集」)
  label: string;
  submitLabel: string;
  initialBody?: string;
  onSubmit: (body: string) => Promise<unknown>;
  // 渡すと「キャンセル」と、候補が閉じているときの Esc で呼ぶ
  onCancel?: () => void;
  autoFocus?: boolean;
};

const kindLabels = { user: "メンバー", team: "チーム", agent: "エージェント" } as const;
const candidateKey = (c: MentionCandidate) => `${c.kind}:${c.id}`;

// 変換確定の Enter(Safari は isComposing が偽で keyCode 229)
const composing = (e: KeyboardEvent) => e.nativeEvent.isComposing || e.keyCode === 229;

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
}: Props) {
  const candidatesQuery = useMentionCandidates(workspaceId, projectId);
  const candidates = useMemo(
    () => (candidatesQuery.data ? mentionCandidateList(candidatesQuery.data) : []),
    [candidatesQuery.data],
  );
  const [draft, setDraft] = useState(initialBody);
  // draft の `@名前` のうちメンションにしたもの(送るときにトークンへ戻す)
  const [mentions, setMentions] = useState<MentionCandidate[]>([]);
  // caret の位置と、@ の後を打っている間はその画面上の位置(候補を出す場所)
  const [caret, setCaret] = useState<{ index: number; position: CaretPosition | null } | null>(null);
  // Esc・外のクリックで候補を閉じた。次に文字を打つまで出さない
  const [dismissed, setDismissed] = useState(false);
  const [sending, setSending] = useState(false);
  const sendingRef = useRef(false);
  const areaRef = useRef<HTMLTextAreaElement>(null);
  const pickerRef = useRef<PickerHandle>(null);
  // 候補を選んだ後に caret を置く位置(値を描き直した後に置く)
  const nextCaret = useRef<number | null>(null);
  const attach = useAttachmentInput({ workspaceId, taskId, areaRef, setText: setDraft });

  const query = caret === null ? null : mentionQueryAt(draft, caret.index);
  const open = query !== null && !dismissed && candidates.length > 0;

  useLayoutEffect(() => {
    const el = areaRef.current;
    if (nextCaret.current === null || el === null) return;
    el.focus();
    el.setSelectionRange(nextCaret.current, nextCaret.current);
    nextCaret.current = null;
  }, [draft]);

  const trackCaret = (el: HTMLTextAreaElement) => {
    const index = el.selectionStart;
    const position = mentionQueryAt(el.value, index) === null ? null : caretPosition(el, index);
    setCaret({ index, position });
  };

  const pick = (keys: string[]) => {
    const target = candidates.find((c) => candidateKey(c) === keys[0]);
    if (target === undefined || caret === null || query === null) return;
    const next = insertMention(draft, caret.index, query, target, mentions);
    nextCaret.current = next.caret;
    setDraft(next.text);
    setMentions(next.mentions);
    setCaret({ index: next.caret, position: null });
  };

  // 添付を送っている間は送らない(送った後に空の入力欄へリンクが差し込まれないように)
  const canSend = draft.trim() !== "" && !sending && !attach.uploading;
  const submit = () => {
    // 送信中の ⌘Enter・クリックは送らない(描き直しを待たずに ref で止める)
    if (sendingRef.current || draft.trim() === "" || attach.uploading) return;
    sendingRef.current = true;
    setSending(true);
    onSubmit(toSourceText(draft, mentions))
      .then(
        () => {
          setDraft("");
          setMentions([]);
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
    if (composing(e)) return;
    if (open) {
      if (e.key === "Escape") {
        // 候補だけを閉じる(編集をやめない)
        e.preventDefault();
        setDismissed(true);
        return;
      }
      if (pickerRef.current?.keyDown(e)) {
        e.preventDefault();
        return;
      }
    }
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

  const position = caret?.position ?? { top: 0, left: 0, height: 0 };

  return (
    <CommentBox
      ref={areaRef}
      label={label}
      value={draft}
      readOnly={sending}
      autoFocus={autoFocus}
      placeholder="コメントを書く"
      onChange={(e) => {
        setDraft(e.target.value);
        setDismissed(false);
        trackCaret(e.target);
      }}
      onSelect={(e) => trackCaret(e.currentTarget)}
      onKeyDown={onKeyDown}
      onPaste={attach.onPaste}
      onDragOver={attach.onDragOver}
      onDrop={attach.onDrop}
      tools={<AttachFileButton onFiles={attach.addFiles} uploading={attach.uploading} />}
      hint="Markdown · @ でメンション"
      overlay={
        <Popover
          label="メンション候補"
          open={open}
          onOpenChange={(next) => {
            if (!next) setDismissed(true);
          }}
          anchor={
            <span
              aria-hidden="true"
              className="pointer-events-none absolute w-0"
              style={{ top: position.top, left: position.left, height: position.height }}
            />
          }
        >
          <Picker
            ref={pickerRef}
            items={candidates}
            query={query ?? ""}
            getKey={candidateKey}
            getLabel={(c) => c.name}
            renderItem={(c) => (
              <>
                <Avatar kind={c.kind} name={c.name} size="sm" />
                <span className="min-w-0 flex-1 truncate">{c.name}</span>
                <span className="text-2xs text-ink-sub">{kindLabels[c.kind]}</span>
              </>
            )}
            selected={[]}
            onChange={pick}
            placeholder="メンション候補"
            emptyText="一致する相手がいません"
          />
        </Popover>
      }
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
