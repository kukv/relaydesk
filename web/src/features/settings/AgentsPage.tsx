import { Bot } from "lucide-react";
import { EmptyState } from "../../ui/EmptyState";

/** エージェント。1 段目は空の状態だけ(エージェントの確認の通知と一緒に 3 段目で使えるようにする)。 */
export function AgentsPage() {
  return (
    <div className="flex flex-col gap-4 p-4 min-[840px]:p-6">
      <h1 className="m-0 text-lg font-semibold">エージェント</h1>
      <EmptyState
        icon={<Bot aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="エージェントは 3 段目で使えるようになります"
        description="タスクを任せたり、確認を求めたりできるようになります"
      />
    </div>
  );
}
