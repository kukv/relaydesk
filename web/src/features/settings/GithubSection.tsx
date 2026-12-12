import { GitBranch } from "lucide-react";
import { EmptyState } from "../../ui/EmptyState";
import { SettingsSection } from "../../ui/Settings";

/** GitHub 連携。1 段目は空の状態だけ(2 段目で使えるようにする)。 */
export function GithubSection() {
  return (
    <SettingsSection title="GitHub 連携">
      <EmptyState
        icon={<GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="GitHub 連携は 2 段目で使えるようになります"
        description="リポジトリをつなぐと、PR の状態をタスクに出せるようになります"
      />
    </SettingsSection>
  );
}
