import { useState, type FormEvent } from "react";
import type { components } from "../../api/schema.gen";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import {
  accountTypeLabels,
  AppActions,
  AppLink,
  AppSetupChoice,
  ExistingAppForm,
  githubIcon,
  InstallationList,
  isAppNameTooLong,
  maxAppNameLength,
  RotatedKeyNote,
  useFocusAfterDelete,
  type GitHubApp,
  type SubmitManifest,
} from "./githubAppParts";
import { ReviewerAppSection } from "./ReviewerAppSection";
import {
  submitManifest as submitToGithub,
  useAddReviewApp,
  useDeleteGithubApp,
  useGithubIntegration,
  useRegisterExistingApp,
  useRemoveReviewApp,
  useRotateAppKey,
  useStartGithubApp,
} from "./useSettings";

type AccountType = components["schemas"]["GitHubAccountType"];
type GitHubReviewApp = components["schemas"]["GitHubReviewApp"];

const deleteText =
  "relaydesk から App の登録を消します。GitHub の App は残るので、GitHub の App の設定から消してください。紐づいた PR と履歴は残ります";
const keepReviewerText = "レビュー用の App の登録は残ります。同じ持ち主で App を登録し直すと、また使えます";
// 既存の App を登録する前に知っておくこと。権限とイベントは Manifest で作る App と同じ
const existingAppNotes = [
  "App の Webhook の URL と秘密を relaydesk の値に書き換えます。ほかで使っている App だと、そちらの Webhook は止まります",
  "Webhook を Active にしておいてください",
  "要る権限: Pull requests(読み書き)、Contents(読み書き)、Checks(読み取り)、Commit statuses(読み取り)、Actions(読み取り)、Issues(読み取り)、Metadata(読み取り)。要るイベント: Pull request、Pull request review、Check suite、Status",
];

/**
 * GitHub 連携: ワークスペースの GitHub App。App が無ければ作成か既存の App の登録のフォーム(管理者だけ)、
 * あれば App とインストールの一覧、管理者には「組織に入れる」「鍵を入れ替える」「登録を消す」。
 * その下にレビュー用の App(App が無くても、登録が残っていれば出す)と、App があればレビューを読む App。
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
  const remove = useDeleteGithubApp(workspaceId);
  const rotate = useRotateAppKey(workspaceId, "implementer");
  // 鍵を入れ替えた App(PUT の応答。サーバが GitHub の今のスラッグを取り込んだもの)。案内(古い鍵を消す)は、今の App が
  // その App のときだけ出す。登録を消したら忘れる
  const [rotated, setRotated] = useState<GitHubApp>();
  const app = integration.data?.app;
  const { headingRef, markDeleted } = useFocusAfterDelete(app);
  const deleteApp = (onDeleted: () => void) =>
    remove.mutate(undefined, {
      onSuccess: () => {
        onDeleted();
        markDeleted();
        setRotated(undefined);
      },
    });
  const rotateKey = (privateKey: string, onRotated: () => void) => {
    rotate.mutate(privateKey, {
      onSuccess: (rotatedApp) => {
        onRotated();
        setRotated(rotatedApp);
      },
    });
  };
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
  const { enabled, canManage, installations, reviewApps, reviewerApp } = integration.data;
  // メニューには出さないが、URL で直に開いたとき
  if (!enabled) {
    return <EmptyState icon={githubIcon} title="この環境では GitHub 連携が設定されていません" />;
  }
  if (app === undefined) {
    return (
      <div className="flex flex-col gap-8">
        <SettingsSection title="GitHub 連携" headingRef={headingRef}>
          {canManage ? (
            <AppSetupChoice
              create={<CreateAppForm workspaceId={workspaceId} submitManifest={submitManifest} />}
              existing={<RegisterExistingAppForm workspaceId={workspaceId} />}
            />
          ) : (
            <EmptyState icon={githubIcon} title="GitHub App はまだ作られていません" />
          )}
        </SettingsSection>
        <ReviewerAppSection
          workspaceId={workspaceId}
          integration={integration.data}
          submitManifest={submitManifest}
          fallbackHeadingRef={headingRef}
        />
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-8">
      <SettingsSection
        title="GitHub 連携"
        headingRef={headingRef}
        action={
          canManage && (
            <AppActions
              app={app}
              confirmTitle="App の登録を消しますか"
              confirmTexts={reviewerApp === undefined ? [deleteText] : [deleteText, keepReviewerText]}
              deleting={remove.isPending}
              onDelete={deleteApp}
              rotating={rotate.isPending}
              onRotate={rotateKey}
            />
          )
        }
      >
        {rotated?.slug === app.slug && <RotatedKeyNote app={rotated} />}
        <div className="flex min-w-0 flex-col gap-1">
          <AppLink app={app} />
          <span className="text-xs text-ink-sub">
            持ち主: {app.owner}({accountTypeLabels[app.ownerType]})
          </span>
        </div>
        <InstallationList label="インストールの一覧" installations={installations} />
      </SettingsSection>
      <ReviewerAppSection
        workspaceId={workspaceId}
        integration={integration.data}
        submitManifest={submitManifest}
        fallbackHeadingRef={headingRef}
      />
      <ReviewApps workspaceId={workspaceId} apps={reviewApps} canManage={canManage} />
    </div>
  );
}

// エージェントがレビューを読んでよい App: 一覧と、管理者には「追加」と「外す」(すぐ足し直せるので確かめない)
function ReviewApps({
  workspaceId,
  apps,
  canManage,
}: {
  workspaceId: string;
  apps: GitHubReviewApp[];
  canManage: boolean;
}) {
  const add = useAddReviewApp(workspaceId);
  const remove = useRemoveReviewApp(workspaceId);
  const [name, setName] = useState("");
  const slug = name.trim();

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (slug === "" || add.isPending) return;
    add.mutate(slug, { onSuccess: () => setName("") });
  };

  return (
    <SettingsSection
      title="レビューを読む App"
      description="エージェントは、リポジトリに書き込める人と、ここにある App のレビューを読みます"
    >
      {apps.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">まだありません。ボットのレビューはエージェントに渡りません</p>
      ) : (
        <RowList label="レビューを読む App の一覧">
          {apps.map((a) => (
            <RowItem key={a.userId}>
              <span className="min-w-0 flex-1 truncate font-semibold">{a.slug}</span>
              {canManage && (
                <Button
                  variant="secondary"
                  size="sm"
                  className="max-[839px]:h-11"
                  aria-label={`${a.slug} を外す`}
                  disabled={remove.isPending}
                  onClick={() => remove.mutate(a.userId)}
                >
                  外す
                </Button>
              )}
            </RowItem>
          ))}
        </RowList>
      )}
      {canManage && (
        // 欄の上の名前と下の説明は同じ高さなので、中央に揃えるとボタンが欄に並ぶ
        <form onSubmit={submit} className="flex max-w-md items-center gap-2">
          <div className="min-w-0 flex-1">
            <TextField
              label="App の名前"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="coderabbitai"
              hint="github.com/apps/ の後ろの名前"
              autoComplete="off"
            />
          </div>
          <Button type="submit" variant="secondary" loading={add.isPending} disabled={slug === ""}>
            追加
          </Button>
        </form>
      )}
    </SettingsSection>
  );
}

// 既存の App の登録: 成功すると連携を取り直し、App の表示に替わる
function RegisterExistingAppForm({ workspaceId }: { workspaceId: string }) {
  const register = useRegisterExistingApp(workspaceId, "implementer");
  return (
    <ExistingAppForm
      notes={existingAppNotes}
      pending={register.isPending}
      onSubmit={(input) => register.mutate(input)}
    />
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
  const tooLong = isAppNameTooLong(name);
  const ready = name.trim() !== "" && !tooLong && (!isOrganization || org !== "");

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
        error={tooLong ? `${maxAppNameLength} 文字まで` : undefined}
        autoComplete="off"
      />
      <Button type="submit" variant="primary" loading={start.isPending} disabled={!ready} className="self-start">
        GitHub で作成
      </Button>
    </form>
  );
}
