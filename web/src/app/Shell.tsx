import type { ReactNode } from "react";
import type { Workspace } from "../features/workspace/useWorkspaces";

// 仮のシェル。Task 6 でサイドメニュー・下部メニューを持つ本物に差し替える。
// ワークスペースの経路(/w/$workspaceId/*)の画面を包み、表示中のワークスペースを受け取る
export function Shell({ children }: { workspace: Workspace; children: ReactNode }) {
  return <>{children}</>;
}
