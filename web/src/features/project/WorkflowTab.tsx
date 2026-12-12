import { useState } from "react";
import { RuleEditorDialog } from "../rules/RuleEditorDialog";
import { RuleList } from "../rules/RuleList";
import type { Rule } from "../rules/useRules";
import { useProject } from "./useProject";

/**
 * プロジェクトの「ワークフロー」タブ: このプロジェクトのルールの一覧と、作成・編集のダイアログ。変えられるのはオーナーだけ。
 */
export function WorkflowTab({
  workspaceId,
  projectId,
  onNavigate,
}: {
  workspaceId: string;
  projectId: string;
  onNavigate: (href: string) => void;
}) {
  const canEdit = useProject(workspaceId, projectId).data?.myRole === "owner";
  // null は閉じている。rule が無ければ作成
  const [editing, setEditing] = useState<{ rule?: Rule } | null>(null);
  return (
    <div className="flex max-w-3xl flex-col gap-4 p-4 min-[840px]:p-6">
      <RuleList
        workspaceId={workspaceId}
        projectId={projectId}
        canEdit={canEdit}
        onCreate={() => setEditing({})}
        onEdit={(rule) => setEditing({ rule })}
        onNavigate={onNavigate}
      />
      <RuleEditorDialog
        workspaceId={workspaceId}
        projectId={projectId}
        rule={editing?.rule}
        open={editing !== null}
        onOpenChange={(open) => !open && setEditing(null)}
      />
    </div>
  );
}
