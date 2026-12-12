import { Dialog } from "../ui/Dialog";
import { Kbd } from "../ui/Kbd";

// デザイン §7 のショートカット。実際の登録は各画面の useShortcut
const shortcuts: { keys: string[]; label: string }[] = [
  { keys: ["C"], label: "新規タスク" },
  { keys: ["J", "K"], label: "下へ・上へ" },
  { keys: ["S"], label: "ステータス" },
  { keys: ["A"], label: "担当者" },
  { keys: ["X"], label: "選択" },
  { keys: ["/"], label: "検索" },
  { keys: ["?"], label: "一覧" },
  { keys: ["Enter"], label: "開く" },
  { keys: ["Esc"], label: "閉じる" },
];

/** ? で開くショートカットの一覧。 */
export function ShortcutHelpDialog({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange} title="キーボードショートカット">
      <ul className="m-0 flex list-none flex-col p-0">
        {shortcuts.map((s) => (
          <li key={s.label} className="flex h-9 items-center gap-3 border-b border-line-soft last:border-b-0">
            <span className="flex-1">{s.label}</span>
            <span className="flex gap-1">
              {s.keys.map((k) => (
                <Kbd key={k}>{k}</Kbd>
              ))}
            </span>
          </li>
        ))}
      </ul>
      <p className="m-0 mt-2 text-xs text-ink-sub">入力中とダイアログを開いている間は、Esc 以外は効きません</p>
    </Dialog>
  );
}
