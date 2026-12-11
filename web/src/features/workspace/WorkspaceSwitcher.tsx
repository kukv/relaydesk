import { ChevronsUpDown } from "lucide-react";
import { Menu } from "../../ui/Menu";
import { useMembers } from "./useMembers";
import { useOtherUnreadCounts } from "./useUnreadCounts";
import { useWorkspaces } from "./useWorkspaces";

/**
 * サイドメニューの先頭の、ワークスペースの枠(デザイン §8.1)。アイコン・名前・人数・他のワークスペースの未読数を出し、
 * 押すと所属ワークスペースのメニューを開く。
 */
export function WorkspaceSwitcher({
  workspaceId,
  onSwitch,
}: {
  workspaceId: string;
  onSwitch: (workspaceId: string) => void;
}) {
  const workspaces = useWorkspaces().data ?? [];
  const current = workspaces.find((w) => w.id === workspaceId);
  const members = useMembers(workspaceId).data;
  const others = useOtherUnreadCounts(workspaceId);
  const name = current?.name ?? "";
  const people = members?.filter((m) => m.principal.kind === "user").length;

  return (
    <Menu
      trigger={
        <button
          type="button"
          aria-label={`ワークスペースを切り替える(現在: ${name})`}
          className="flex w-full items-center gap-2.5 rounded-card border border-line bg-surface px-2 py-[7px] text-left shadow-xs hover:border-ink/20 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
        >
          <span
            aria-hidden="true"
            className="flex size-[26px] shrink-0 items-center justify-center rounded-control bg-accent text-xs font-bold text-on-accent"
          >
            {[...name.trim()][0] ?? ""}
          </span>
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="truncate font-semibold">{name}</span>
            {people !== undefined && <span className="text-2xs text-ink-sub">{`メンバー ${people} 人`}</span>}
          </span>
          {others > 0 && (
            <span
              title="他のワークスペースの未読"
              className="rounded-card bg-line px-[5px] text-2xs font-semibold text-ink tabular-nums"
            >
              {`他 ${others}`}
            </span>
          )}
          <ChevronsUpDown aria-hidden="true" className="size-3.5 shrink-0 text-ink-sub" strokeWidth={2} />
        </button>
      }
      items={workspaces.map((w) => ({
        label: w.name,
        checked: w.id === workspaceId,
        onSelect: () => onSwitch(w.id),
      }))}
    />
  );
}
