import { Bot } from "lucide-react";
import { cx } from "../../ui/cx";
import { EmptyState } from "../../ui/EmptyState";

/**
 * エージェント。1 段目は空の状態だけ(エージェントの確認の通知と一緒に 3 段目で使えるようにする)。
 * embedded は設定の枠の中に出すとき(余白は枠が持ち、見出しは節の h2)。
 */
export function AgentsPage({ embedded = false }: { embedded?: boolean }) {
  return (
    <div className={cx("flex flex-col gap-4", !embedded && "p-4 min-[840px]:p-6")}>
      {embedded ? (
        <h2 className="m-0 text-base font-semibold">エージェント</h2>
      ) : (
        <h1 className="m-0 text-lg font-semibold">エージェント</h1>
      )}
      <EmptyState
        icon={<Bot aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="エージェントは 3 段目で使えるようになります"
        description="タスクを任せたり、確認を求めたりできるようになります"
      />
    </div>
  );
}
