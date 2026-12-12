import { MessageSquare, SquareCheck, X } from "lucide-react";
import { type KeyboardEvent, type MouseEvent, useEffect, useId, useRef, useState } from "react";
import { spaClick } from "../../app/spaLink";
import { Dialog } from "../../ui/Dialog";
import { IconButton } from "../../ui/IconButton";
import { Kbd } from "../../ui/Kbd";
import {
  Highlight,
  SearchField,
  SearchGroup,
  SearchHint,
  SearchMessage,
  SearchResultLink,
  SearchResults,
} from "../../ui/Search";
import { useProjects } from "../project/useProjects";
import { highlight } from "./highlight";
import { maxSearchLength, searchLength, useSearch } from "./useSearch";

type Props = {
  workspaceId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // 結果を開く(経路に依存しない。Shell が router の navigate を渡す)
  onNavigate: (href: string) => void;
};

/** `/` で開く検索(デザイン §8.4)。タスクとコメントに分けて出し、↑↓ Enter Esc で操作する。「すべての結果」の画面は持たない。 */
export function SearchDialog({ workspaceId, open, onOpenChange, onNavigate }: Props) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title="検索" variant="palette" footer={<Hints />}>
      {/* 閉じている間は描かず、開くたびに入力を空にする */}
      {open && (
        <SearchBody
          workspaceId={workspaceId}
          onOpen={(href) => {
            onOpenChange(false);
            onNavigate(href);
          }}
          onClose={() => onOpenChange(false)}
        />
      )}
    </Dialog>
  );
}

function Hints() {
  // スマホにはキーボードが無いので出さない
  return (
    <span className="flex flex-wrap items-center gap-3.5 max-[839px]:hidden">
      <SearchHint keys={["↑", "↓"]} label="選ぶ" />
      <SearchHint keys={["↵"]} label="開く" />
      <SearchHint keys={["Esc"]} label="閉じる" />
    </span>
  );
}

type Row = { key: string; href: string; kind: "task" | "comment" };

function SearchBody({
  workspaceId,
  onOpen,
  onClose,
}: {
  workspaceId: string;
  onOpen: (href: string) => void;
  onClose: () => void;
}) {
  const id = useId();
  // 見えている文字と、探す文字。IME の変換中は探す文字を変えない(確定したら変える)
  const [text, setText] = useState("");
  const [q, setQ] = useState("");
  const composing = useRef(false);
  const [active, setActive] = useState(0);
  const { query, term } = useSearch(workspaceId, q);
  const projects = useProjects(workspaceId).data;

  const trimmed = q.trim();
  const tooLong = searchLength(q) > maxSearchLength;
  const data = query.data;
  const tasks = data?.tasks ?? [];
  const comments = data?.comments ?? [];
  const base = `/w/${workspaceId}/tasks/`;
  const rows: Row[] = [
    ...tasks.map((t) => ({ key: `task:${t.id}`, href: base + encodeURIComponent(t.key), kind: "task" as const })),
    ...comments.map((c) => ({ key: `comment:${c.id}`, href: base + encodeURIComponent(c.taskKey), kind: "comment" as const })),
  ];
  const activeIndex = Math.min(active, rows.length - 1);
  const rowId = (i: number) => `${id}-row-${i}`;

  // 結果が変わったら先頭を選ぶ
  const [lastData, setLastData] = useState(data);
  if (data !== lastData) {
    setLastData(data);
    setActive(0);
  }

  // フォーカスは検索欄にあるので、選んだ行は自分でスクロールして見せる(jsdom は scrollIntoView を持たない)
  useEffect(() => {
    document.getElementById(`${id}-row-${activeIndex}`)?.scrollIntoView?.({ block: "nearest" });
  }, [id, activeIndex]);

  const onKeyDown = (e: KeyboardEvent<HTMLInputElement>) => {
    // 変換確定の Enter・矢印で選ばない(Safari は isComposing が偽で keyCode 229)
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    if (e.key === "ArrowDown") {
      e.preventDefault();
      setActive(Math.min(activeIndex + 1, rows.length - 1));
    } else if (e.key === "ArrowUp") {
      e.preventDefault();
      setActive(Math.max(activeIndex - 1, 0));
    } else if (e.key === "Enter") {
      e.preventDefault();
      // 打ち終えるのを待っている間(結果が前のキーワードのもの)は開かない
      if (term !== trimmed) return;
      const row = rows[activeIndex];
      if (row !== undefined) onOpen(row.href);
    }
  };

  const message =
    trimmed === ""
      ? "タスクのタイトル・本文とコメントから探します"
      : tooLong
        ? `${maxSearchLength} 文字までで入力してください`
        : query.isError && term === trimmed
          ? "検索できませんでした。時間をおいてもう一度試してください"
          : data === undefined
            ? "探しています…"
            : rows.length === 0
              ? term === trimmed
                ? "一致するタスクとコメントはありません"
                : "探しています…"
              : null;

  const expanded = message === null;
  const listId = `${id}-results`;

  const link = (row: Row, i: number) => ({
    id: rowId(i),
    href: row.href,
    active: i === activeIndex,
    onClick: (e: MouseEvent<HTMLAnchorElement>) => spaClick(e, onOpen),
    onMouseMove: () => setActive(i),
  });

  return (
    <>
      <SearchField
        label="タスクとコメントを検索"
        placeholder="キーワードで探す"
        data-autofocus
        value={text}
        role="combobox"
        aria-autocomplete="list"
        aria-expanded={expanded}
        aria-controls={expanded ? listId : undefined}
        aria-activedescendant={expanded && activeIndex >= 0 ? rowId(activeIndex) : undefined}
        onChange={(e) => {
          setText(e.target.value);
          if (!composing.current && !(e.nativeEvent as InputEvent).isComposing) setQ(e.target.value);
        }}
        onCompositionStart={() => {
          composing.current = true;
        }}
        onCompositionEnd={(e) => {
          composing.current = false;
          setQ(e.currentTarget.value);
        }}
        onKeyDown={onKeyDown}
        trailing={
          <>
            <span className="max-[839px]:hidden">
              <Kbd>Esc</Kbd>
            </span>
            <IconButton
              size="sm"
              label="閉じる"
              onClick={onClose}
              className="min-[840px]:hidden"
              icon={<X aria-hidden="true" className="size-4" strokeWidth={2} />}
            />
          </>
        }
      />
      <div className="flex min-h-0 flex-col overflow-y-auto p-1.5">
        {message !== null ? (
          <SearchMessage>{message}</SearchMessage>
        ) : (
          <SearchResults id={listId} label="検索結果">
            {tasks.length > 0 && (
              <SearchGroup label="タスク" count={tasks.length}>
                {tasks.map((t, i) => (
                  <SearchResultLink
                    key={t.id}
                    {...link(rows[i], i)}
                    icon={<SquareCheck aria-hidden="true" className="size-4" strokeWidth={1.8} />}
                  >
                    <span className="w-14 shrink-0 text-xs text-ink-sub tabular-nums">{t.key}</span>
                    <span className="min-w-0 flex-1 truncate font-medium">
                      <Highlight parts={highlight(t.title, term)} />
                    </span>
                    <span className="shrink-0 text-2xs text-ink-sub max-[839px]:hidden">
                      {projects?.find((p) => p.id === t.projectId)?.name}
                    </span>
                  </SearchResultLink>
                ))}
              </SearchGroup>
            )}
            {comments.length > 0 && (
              <SearchGroup label="コメント" count={comments.length}>
                {comments.map((c, j) => {
                  const i = tasks.length + j;
                  return (
                    <SearchResultLink
                      key={c.id}
                      {...link(rows[i], i)}
                      icon={<MessageSquare aria-hidden="true" className="size-4" strokeWidth={1.8} />}
                    >
                      <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                        <span className="break-words">
                          <Highlight parts={highlight(c.excerpt, term)} />
                        </span>
                        <span className="truncate text-2xs text-ink-sub">
                          {c.taskKey} {c.taskTitle}
                        </span>
                      </span>
                    </SearchResultLink>
                  );
                })}
              </SearchGroup>
            )}
          </SearchResults>
        )}
      </div>
    </>
  );
}
