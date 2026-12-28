import { useState } from "react";
import { Dialog } from "../../ui/Dialog";
import { Picker } from "../../ui/Picker";
import { maxSearchLength, searchLength, useSearch } from "../search/useSearch";
import { useRelationMutations, type RelationChoice } from "./useRelationMutations";
import { useRelations } from "./useTask";

// 関連の相手を検索 API で探して足すダイアログ(検索ダイアログと同じ useSearch。打ち終えて 250ms 後に探す)。プロジェクトをまたいでよく、
// 見られるかはサーバが決める。入力が空の間は探さず、IME の変換中の文字でも探さない(Picker が知らせない)
export function AddRelationDialog({
  workspaceId,
  taskId,
  choice,
  onClose,
}: {
  workspaceId: string;
  taskId: string;
  choice: RelationChoice;
  onClose: () => void;
}) {
  const [query, setQuery] = useState("");
  const { query: search, term } = useSearch(workspaceId, query);
  const relations = useRelations(workspaceId, taskId).data ?? [];
  const { add } = useRelationMutations(workspaceId, taskId);
  // 自分自身と、すでに関連のあるタスク
  const exclude = new Set([taskId, ...relations.map((r) => r.taskId)]);
  const trimmed = query.trim();
  const tooLong = searchLength(query) > maxSearchLength;
  // 空・長すぎる入力では前の結果を残さない
  const items = trimmed === "" || tooLong ? [] : (search.data?.tasks ?? []).filter((t) => !exclude.has(t.id));
  const emptyText =
    trimmed === ""
      ? "タイトルの一部を入力してください"
      : tooLong
        ? `${maxSearchLength} 文字までで入力してください`
        : search.isError && term === trimmed
          ? "探せませんでした。時間をおいてもう一度試してください"
          : term !== trimmed || search.isPending
            ? "探しています…"
            : "一致するタスクがありません";
  return (
    <Dialog open onOpenChange={onClose} title={`関連を追加: ${choice.label}`}>
      <Picker
        items={items}
        getKey={(t) => t.id}
        getLabel={(t) => `${t.key} ${t.title}`}
        selected={[]}
        onChange={([otherId]) => {
          add.mutate({ choice, otherId });
          onClose();
        }}
        onQueryChange={setQuery}
        emptyText={emptyText}
        placeholder="タスクを探す…"
        autoFocus
      />
    </Dialog>
  );
}
