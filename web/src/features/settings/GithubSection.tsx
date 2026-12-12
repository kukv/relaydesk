import { GitBranch } from "lucide-react";
import { useState, type FormEvent } from "react";
import type { components } from "../../api/schema.gen";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import {
  submitManifest as submitToGithub,
  useDeleteGithubApp,
  useGithubIntegration,
  useStartGithubApp,
} from "./useSettings";

/** GitHub のアカウントの種類の表示。 */
export const accountTypeLabels = { User: "個人", Organization: "組織" } as const;

type AccountType = components["schemas"]["GitHubAccountType"];
type GitHubApp = components["schemas"]["GitHubApp"];
type SubmitManifest = (url: string, manifest: string) => void;

const icon = <GitBranch aria-hidden="true" className="size-7" strokeWidth={1.6} />;

const deleteText =
  "relaydesk から App の登録を消します。GitHub の App は残るので、GitHub の App の設定から消してください。紐づいた PR と履歴は残ります";

/**
 * GitHub 連携: ワークスペースの GitHub App。App が無ければ作成のフォーム(管理者だけ)、
 * あれば App とインストールの一覧、管理者には「組織に入れる」と「登録を消す」。
 * submitManifest は GitHub へ Manifest を送る関数(テストと Story で差し替える)。
 */
export function GithubSection({
  workspaceId,
  submitManifest = submitToGithub,
}: {
  workspaceId: string;
  submitManifest?: SubmitManifest;
}) {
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
  const { enabled, canManage, installations, app } = integration.data;
  // メニューには出さないが、URL で直に開いたとき
  if (!enabled) {
    return <EmptyState icon={icon} title="この環境では GitHub 連携が設定されていません" />;
  }
  if (app === undefined) {
    return (
      <SettingsSection title="GitHub 連携">
        {canManage ? (
          <CreateAppForm workspaceId={workspaceId} submitManifest={submitManifest} />
        ) : (
          <EmptyState icon={icon} title="GitHub App はまだ作られていません" />
        )}
      </SettingsSection>
    );
  }
  return (
    <SettingsSection
      title="GitHub 連携"
      action={canManage && <AppActions workspaceId={workspaceId} app={app} />}
    >
      <div className="flex min-w-0 flex-col gap-1">
        <a href={app.url} target="_blank" rel="noreferrer" className="truncate font-semibold text-accent underline">
          {app.name}
        </a>
        <span className="text-xs text-ink-sub">
          持ち主: {app.owner}({accountTypeLabels[app.ownerType]})
        </span>
      </div>
      {installations.length === 0 ? (
        <EmptyState icon={icon} title="まだインストールされていません" />
      ) : (
        <RowList label="インストールの一覧">
          {installations.map((i) => (
            <RowItem key={i.id}>
              <span className="min-w-0 flex-1 truncate font-semibold">{i.account}</span>
              <span className="text-xs text-ink-sub">{accountTypeLabels[i.accountType]}</span>
            </RowItem>
          ))}
        </RowList>
      )}
    </SettingsSection>
  );
}

// App があるときの管理者の操作: 「組織に入れる」(GitHub の画面へのリンク)と「登録を消す」(確認してから)
function AppActions({ workspaceId, app }: { workspaceId: string; app: GitHubApp }) {
  const remove = useDeleteGithubApp(workspaceId);
  const [confirming, setConfirming] = useState(false);
  return (
    <div className="flex flex-wrap items-center gap-2">
      <a
        href={app.installUrl}
        target="_blank"
        rel="noreferrer"
        className="inline-flex h-8 items-center rounded-control border border-line bg-surface px-3 text-ui text-ink hover:bg-ground"
      >
        組織に入れる
      </a>
      <Button variant="secondary" onClick={() => setConfirming(true)}>
        登録を消す
      </Button>
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title="App の登録を消しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirming(false)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => remove.mutate(undefined, { onSuccess: () => setConfirming(false) })}
            >
              登録を消す
            </Button>
          </>
        }
      >
        <p className="m-0">{deleteText}</p>
      </Dialog>
    </div>
  );
}

// App の作成: 組織か個人か・組織名・App の名前を入れ、GitHub の作成の画面へ Manifest を送る。
// 名前の既定値は、組織なら relaydesk-{組織名}、個人なら空。利用者が名前を書き換えたら組織名に追従しない
function CreateAppForm({ workspaceId, submitManifest }: { workspaceId: string; submitManifest: SubmitManifest }) {
  const start = useStartGithubApp(workspaceId);
  const [accountType, setAccountType] = useState<AccountType>("Organization");
  const [organization, setOrganization] = useState("");
  const [editedName, setEditedName] = useState<string | null>(null);
  const isOrganization = accountType === "Organization";
  const org = organization.trim();
  const name = editedName ?? (isOrganization && org !== "" ? `relaydesk-${org}` : "");
  const ready = name.trim() !== "" && (!isOrganization || org !== "");

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready) return;
    start.mutate(
      isOrganization ? { accountType, organization: org, name: name.trim() } : { accountType, name: name.trim() },
      { onSuccess: ({ url, manifest }) => submitManifest(url, manifest) },
    );
  };

  return (
    <form onSubmit={submit} className="flex max-w-md flex-col gap-3">
      {/* 縦並びのフォームで切り替えの溝が横に伸びないよう、包んで中身の幅にする */}
      <div>
        <SegmentedControl
          label="App を作るアカウント"
          items={[
            { value: "Organization", label: accountTypeLabels.Organization },
            { value: "User", label: accountTypeLabels.User },
          ]}
          value={accountType}
          onChange={(v) => setAccountType(v as AccountType)}
        />
      </div>
      {isOrganization && (
        <TextField
          label="組織名"
          value={organization}
          onChange={(e) => setOrganization(e.target.value)}
          placeholder="your-org"
          autoComplete="off"
        />
      )}
      <TextField
        label="App の名前"
        value={name}
        onChange={(e) => setEditedName(e.target.value)}
        autoComplete="off"
      />
      <Button type="submit" variant="primary" loading={start.isPending} disabled={!ready} className="self-start">
        GitHub で作成
      </Button>
    </form>
  );
}
