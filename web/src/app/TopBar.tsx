import { MoreHorizontal } from "lucide-react";
import { useSession } from "../features/session/useSession";
import { WorkspaceSwitcher } from "../features/workspace/WorkspaceSwitcher";
import { Avatar } from "../ui/Avatar";
import { IconButton } from "../ui/IconButton";
import { AccountMenu } from "./AccountMenu";

/**
 * スマホ(840px 未満)の上部の帯。サイドメニューの先頭のワークスペースの枠と、下のアカウントのメニューの代わり
 * (見本 A-mobile に無いので Ruling 12 で決めた置き場所)。
 */
export function TopBar({
  workspaceId,
  onNavigate,
  onSignOut,
}: {
  workspaceId: string;
  onNavigate: (href: string) => void;
  onSignOut: () => void;
}) {
  const me = useSession().data;
  return (
    <header
      aria-label="ワークスペースとアカウント"
      className="flex shrink-0 items-center gap-2 border-b border-line bg-surface px-3 py-2"
    >
      <div className="min-w-0 flex-1">
        <WorkspaceSwitcher workspaceId={workspaceId} onSwitch={(id) => onNavigate(`/w/${id}/inbox`)} />
      </div>
      <AccountMenu
        trigger={
          <IconButton
            size="sm"
            label="アカウントのメニュー"
            // タップ対象 44px(Ruling 6: 部品でなく画面側で取る)
            className="max-[839px]:size-11"
            icon={
              me ? (
                <Avatar kind="user" name={me.displayName} size="lg" />
              ) : (
                <MoreHorizontal aria-hidden="true" className="size-4" strokeWidth={1.8} />
              )
            }
          />
        }
        onNavigate={onNavigate}
        onSignOut={onSignOut}
      />
    </header>
  );
}
