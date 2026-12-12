import { GitBranch } from "lucide-react";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { useGithubIntegration } from "./useSettings";

/** GitHub のアカウントの種類の表示。 */
export const accountTypeLabels = { User: "個人", Organization: "組織" } as const;

const icon = <GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />;

/** GitHub 連携: ワークスペースの App のインストールの一覧(App の作成と管理の操作は別に足す)。 */
export function GithubSection({ workspaceId }: { workspaceId: string }) {
  const integration = useGithubIntegration(workspaceId);
  if (integration.isError && integration.data === undefined) {
    return (
      <SettingsSection title="GitHub 連携">
        <ErrorState
          message="GitHub 連携を読み込めませんでした"
          onRetry={() => void integration.refetch()}
          retrying={integration.isFetching}
        />
      </SettingsSection>
    );
  }
  if (integration.data === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const { enabled, installations } = integration.data;
  // メニューには出さないが、URL で直に開いたとき
  if (!enabled) {
    return <EmptyState icon={icon} title="この環境では GitHub 連携が設定されていません" />;
  }
  return (
    <SettingsSection title="GitHub 連携">
      {installations.length === 0 ? (
        <EmptyState icon={icon} title="まだインストールされていません" />
      ) : (
        <RowList label="インストールの一覧">
          {installations.map((i) => (
            <RowItem key={i.id}>
              <span className="min-w-0 flex-1 truncate font-semibold">{i.account}</span>
              <span className="text-xs text-ink-sub">{accountTypeLabels[i.accountType]}</span>
              <span className="text-xs text-ink-sub">リポジトリ {i.repositoryCount} 件</span>
            </RowItem>
          ))}
        </RowList>
      )}
    </SettingsSection>
  );
}
