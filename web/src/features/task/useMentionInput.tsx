import {
  useCallback,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ChangeEvent,
  type KeyboardEvent,
  type ReactNode,
  type RefObject,
  type SyntheticEvent,
} from "react";
import { Avatar } from "../../ui/Avatar";
import { caretPosition, type CaretPosition } from "../../ui/caret";
import { Picker, type PickerHandle } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import {
  insertMention,
  mentionCandidateList,
  mentionedAgents,
  mentionQueryAt,
  reconcileMentions,
  toDisplayText,
  toSourceText,
  useMentionCandidates,
  type MentionCandidate,
} from "./mentions";

// 入力欄のメンション(コメント・タスクの本文で共通)。@ で caret の位置に候補を出し、選んだら `@名前 ` を入れる。
// 入力欄には `@名前` で見せ、保存用の本文(トークン)は source() で作る

const kindLabels = { user: "メンバー", team: "チーム", agent: "エージェント" } as const;
const candidateKey = (c: MentionCandidate) => `${c.kind}:${c.id}`;

/** 変換確定の Enter(Safari は isComposing が偽で keyCode 229)。 */
export const composing = (e: KeyboardEvent) => e.nativeEvent.isComposing || e.keyCode === 229;

export function useMentionInput({
  workspaceId,
  projectId,
  areaRef,
  initialSource,
}: {
  workspaceId: string;
  projectId: string;
  areaRef: RefObject<HTMLTextAreaElement | null>;
  initialSource: string;
}) {
  const candidatesQuery = useMentionCandidates(workspaceId, projectId);
  const candidates = useMemo(
    () => (candidatesQuery.data ? mentionCandidateList(candidatesQuery.data) : []),
    [candidatesQuery.data],
  );
  // 入力欄の文字と、その `@名前` のうちメンションにしたもの(送るときにトークンへ戻す)。一緒に変える
  const [state, setState] = useState<{ text: string; mentions: MentionCandidate[] }>({
    text: initialSource,
    mentions: [],
  });
  // 初期の本文を名前で見せたか。候補が届いたら(失敗したらトークンのまま)一度だけ変える
  const [converted, setConverted] = useState(initialSource === "");
  if (!converted && !candidatesQuery.isPending) {
    setConverted(true);
    if (candidatesQuery.data) setState(toDisplayText(initialSource, candidates));
  }
  const loading = !converted && candidatesQuery.isPending;
  // caret の位置と、@ の後を打っている間はその画面上の位置(候補を出す場所)
  const [caret, setCaret] = useState<{ index: number; position: CaretPosition | null } | null>(null);
  // Esc・外のクリックで候補を閉じた。次に文字を打つまで出さない
  const [dismissed, setDismissed] = useState(false);
  const pickerRef = useRef<PickerHandle>(null);
  // 候補を選んだ後に caret を置く位置(値を描き直した後に置く)
  const nextCaret = useRef<number | null>(null);

  const draft = state.text;
  const query = caret === null ? null : mentionQueryAt(draft, caret.index);
  const open = query !== null && !dismissed && candidates.length > 0;

  useLayoutEffect(() => {
    const el = areaRef.current;
    if (nextCaret.current === null || el === null) return;
    el.focus();
    el.setSelectionRange(nextCaret.current, nextCaret.current);
    nextCaret.current = null;
  }, [draft, areaRef]);

  const trackCaret = (el: HTMLTextAreaElement) => {
    const index = el.selectionStart;
    const position = mentionQueryAt(el.value, index) === null ? null : caretPosition(el, index);
    setCaret({ index, position });
  };

  // 添付のリンクの差し込みで使う。変わった範囲に掛かる `@名前` のメンションは reconcileMentions で外れる
  const setDraft = useCallback((update: string | ((prev: string) => string)) => {
    setState((s) => {
      const text = typeof update === "function" ? update(s.text) : update;
      return { text, mentions: reconcileMentions(s.text, text, s.mentions) };
    });
  }, []);

  const pick = (keys: string[]) => {
    const target = candidates.find((c) => candidateKey(c) === keys[0]);
    if (target === undefined || caret === null || query === null) return;
    const next = insertMention(draft, caret.index, query, target, state.mentions);
    nextCaret.current = next.caret;
    setState({ text: next.text, mentions: next.mentions });
    setCaret({ index: next.caret, position: null });
  };

  const onChange = (e: ChangeEvent<HTMLTextAreaElement>) => {
    const text = e.target.value;
    const at = e.target.selectionEnd;
    setState((s) => ({ text, mentions: reconcileMentions(s.text, text, s.mentions, at) }));
    setDismissed(false);
    trackCaret(e.target);
  };

  const onSelect = (e: SyntheticEvent<HTMLTextAreaElement>) => trackCaret(e.currentTarget);

  /** 候補の操作に使ったら true。呼ぶ側はそれ以外のキーだけを扱う。 */
  const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>): boolean => {
    if (composing(e) || !open) return false;
    if (e.key === "Escape") {
      // 候補だけを閉じる(編集をやめない)
      e.preventDefault();
      setDismissed(true);
      return true;
    }
    if (pickerRef.current?.keyDown(e)) {
      e.preventDefault();
      return true;
    }
    return false;
  };

  const position = caret?.position ?? { top: 0, left: 0, height: 0 };
  const overlay: ReactNode = (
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
  );

  return {
    draft,
    setDraft,
    // 本文に今あるエージェントのメンション(文中の順、重複なし)
    mentionedAgents: mentionedAgents(state.text, state.mentions),
    source: () => toSourceText(state.text, state.mentions),
    reset: () => setState({ text: "", mentions: [] }),
    loading,
    onChange,
    onSelect,
    onKeyDown,
    overlay,
  };
}
