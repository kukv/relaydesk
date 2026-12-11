import { Workflow } from "lucide-react";
import { EmptyState } from "../../ui/EmptyState";

/** プロジェクトの「ワークフロー」タブ。1 段目は空の状態だけ(ルールエンジンは 2 段目)。 */
export function WorkflowTab() {
  return (
    <EmptyState
      icon={<Workflow aria-hidden="true" className="size-7" strokeWidth={1.6} />}
      title="ワークフローは 2 段目で使えるようになります"
      description="ステータスの変化などをきっかけに、担当者やプロパティを自動で変えられるようになります"
    />
  );
}
