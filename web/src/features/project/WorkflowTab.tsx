import { RuleList } from "../rules/RuleList";
import { useProject } from "./useProject";

/**
 * プロジェクトの「ワークフロー」タブ: このプロジェクトのルールの一覧。変えられるのはオーナーだけ。
 * 追加・編集のダイアログは Task 9 でつなぐ。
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
  return (
    <div className="flex max-w-3xl flex-col gap-4 p-4 min-[840px]:p-6">
      <RuleList
        workspaceId={workspaceId}
        projectId={projectId}
        canEdit={canEdit}
        onCreate={() => {}}
        onEdit={() => {}}
        onNavigate={onNavigate}
      />
    </div>
  );
}
