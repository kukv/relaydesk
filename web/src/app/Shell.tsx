import { useNavigate, useRouterState } from "@tanstack/react-router";
import { useEffect, useState, type ReactNode } from "react";
import { CreateProjectDialog } from "../features/project/CreateProjectDialog";
import { useProjects, type Project } from "../features/project/useProjects";
import { SearchDialog } from "../features/search/SearchDialog";
import { useUnreadCount } from "../features/workspace/useUnreadCounts";
import { BottomNav } from "./BottomNav";
import { ShortcutHelpDialog } from "./ShortcutHelpDialog";
import { useShortcut } from "./shortcuts";
import { Sidebar } from "./Sidebar";
import { TopBar } from "./TopBar";
import { useIsNarrow } from "./useIsNarrow";
import { useSignOut } from "./useSignOut";

const APP_NAME = "relaydesk";

// ブラウザのタブに出す画面名。経路の /w/<ws>/ の後ろから決める
function screenName(pathname: string, workspaceId: string, projects: Project[] | undefined): string | null {
  const [first, second, third] = pathname.slice(`/w/${workspaceId}/`.length).split("/");
  switch (first) {
    case "inbox":
      return "Inbox";
    case "my-tasks":
      return "マイタスク";
    case "projects":
      // /projects/archived はアーカイブ済みの一覧(プロジェクトの経路は /projects/<id>/<tab>)
      if (second === "archived" && third === undefined) {
        return "アーカイブ済みのプロジェクト";
      }
      return projects?.find((p) => p.id === second)?.name ?? "プロジェクト";
    case "settings":
      return "設定";
    case "tasks":
      return second ? decodeURIComponent(second) : null;
    default:
      return null;
  }
}

// `(<未読数>) <画面名> - relaydesk`。0 なら括弧を付けない
function useDocumentTitle(name: string | null, unread: number): void {
  useEffect(() => {
    const prefix = unread > 0 ? `(${unread}) ` : "";
    document.title = name === null ? `${prefix}${APP_NAME}` : `${prefix}${name} - ${APP_NAME}`;
  }, [name, unread]);
  // ワークスペースの外(ウェルカム・招待)へ出たら元に戻す
  useEffect(() => () => void (document.title = APP_NAME), []);
}

/** ワークスペースの中の画面を包む枠。広い画面はサイドメニュー、スマホは上部の帯と下部メニュー。 */
export function Shell({ workspaceId, children }: { workspaceId: string; children: ReactNode }) {
  const narrow = useIsNarrow();
  const navigate = useNavigate();
  const pathname = useRouterState({ select: (s) => s.location.pathname });
  const signOut = useSignOut();
  const unread = useUnreadCount(workspaceId).data ?? 0;
  const projects = useProjects(workspaceId).data;
  const [helpOpen, setHelpOpen] = useState(false);
  const [searchOpen, setSearchOpen] = useState(false);
  const [creatingProject, setCreatingProject] = useState(false);

  useShortcut("?", () => setHelpOpen(true));
  // 押した / が開いた検索欄に入らないよう既定の動きを止める
  useShortcut("/", (e) => {
    e.preventDefault();
    setSearchOpen(true);
  });
  useDocumentTitle(screenName(pathname, workspaceId, projects), unread);

  const onNavigate = (href: string) => void navigate({ href });

  return (
    <div className={narrow ? "flex h-svh flex-col bg-ground" : "flex h-svh bg-ground"}>
      {!narrow && (
        <Sidebar
          workspaceId={workspaceId}
          pathname={pathname}
          onNavigate={onNavigate}
          onSearch={() => setSearchOpen(true)}
          onCreateProject={() => setCreatingProject(true)}
          onSignOut={() => void signOut()}
        />
      )}
      {narrow && <TopBar workspaceId={workspaceId} onNavigate={onNavigate} onSignOut={() => void signOut()} />}
      {/* relative: 中の sr-only(absolute)が main のスクロールを抜けて文書を伸ばし、最下部からさらにスクロールできてしまうのを防ぐ */}
      <main className="relative min-h-0 min-w-0 flex-1 overflow-y-auto">{children}</main>
      {narrow && (
        <BottomNav
          workspaceId={workspaceId}
          pathname={pathname}
          onNavigate={onNavigate}
          onSearch={() => setSearchOpen(true)}
        />
      )}
      <ShortcutHelpDialog open={helpOpen} onOpenChange={setHelpOpen} />
      <SearchDialog
        workspaceId={workspaceId}
        open={searchOpen}
        onOpenChange={setSearchOpen}
        onNavigate={onNavigate}
      />
      <CreateProjectDialog
        workspaceId={workspaceId}
        open={creatingProject}
        onOpenChange={setCreatingProject}
        onCreated={(p) => onNavigate(`/w/${workspaceId}/projects/${p.id}/tasks`)}
      />
    </div>
  );
}
