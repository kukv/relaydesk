import { useState, type FormEvent, type RefObject } from "react";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { SettingsSection } from "../../ui/Settings";
import { TextField } from "../../ui/TextField";
import {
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
import {
  useDeleteReviewerApp,
  useRegisterExistingApp,
  useRotateAppKey,
  useStartReviewerApp,
  type GitHubIntegration,
} from "./useSettings";

const nameSuffix = "-reviewer";

// 既定の名前は {実装用の名前}-reviewer。長ければ -reviewer の前を切って上限に収める
function defaultName(implementerName: string): string {
  return [...implementerName].slice(0, maxAppNameLength - nameSuffix.length).join("") + nameSuffix;
}

/**
 * レビュー用の App(エージェントのレビューを書く、2 つ目の App)。無ければ作成か既存の App の登録のフォーム(管理者だけ。
 * 実装用の App も無ければ節ごと出さない)、あれば App とインストールの一覧、管理者には「組織に入れる」「鍵を入れ替える」
 * 「登録を消す」。実装用の App が無いか持ち主が違って使えない間は、そのことと、どうすればよいかを知らせる。
 * fallbackHeadingRef は、登録を消して節ごと無くなったときに、フォーカスを移す見出し。
 * エージェントが読んでよいレビューの書き手を決める「レビューを読む App」(GithubSection の ReviewApps)とは別のもの。
 */
export function ReviewerAppSection({
  workspaceId,
  integration,
  submitManifest,
  fallbackHeadingRef,
}: {
  workspaceId: string;
  integration: GitHubIntegration;
  submitManifest: SubmitManifest;
  fallbackHeadingRef?: RefObject<HTMLHeadingElement | null>;
}) {
  const {
    app: implementer,
    reviewerApp: app,
    reviewerAppOwnerMismatch: ownerMismatch,
    canManage,
    installations,
    reviewerInstallations,
  } = integration;
  const remove = useDeleteReviewerApp(workspaceId);
  const rotate = useRotateAppKey(workspaceId, "reviewer");
  // 鍵を入れ替えた App(PUT の応答。サーバが GitHub の今のスラッグを取り込んだもの)。案内(古い鍵を消す)は、今の App が
  // その App のときだけ出す。登録を消したら忘れる
  const [rotated, setRotated] = useState<GitHubApp>();
  const { headingRef, markDeleted } = useFocusAfterDelete(app, fallbackHeadingRef);
  if (implementer === undefined && app === undefined) return null;
  if (app === undefined && !canManage) {
    return (
      <SettingsSection title="レビュー用の App" headingRef={headingRef}>
        <EmptyState icon={githubIcon} title="レビュー用の App はまだ作られていません" />
      </SettingsSection>
    );
  }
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
  // インストールの ID は App ごとに違うので、アカウントで比べる。App が無ければ比べない(古い server は reviewerInstallations を返さない)。
  // 持ち主が違えば入れられないので、知らせない
  const missing =
    app === undefined || ownerMismatch
      ? []
      : installations.filter((i) => !reviewerInstallations.some((r) => r.account === i.account));
  return (
    <SettingsSection
      title="レビュー用の App"
      description="エージェントのレビューを、PR を出す App と別の名前で書きます"
      headingRef={headingRef}
      action={
        app !== undefined &&
        canManage && (
          <AppActions
            app={app}
            confirmTitle="レビュー用の App の登録を消しますか"
            confirmTexts={[
              "relaydesk からレビュー用の App の登録を消します。GitHub の App は残るので、GitHub の App の設定から消してください",
            ]}
            deleting={remove.isPending}
            onDelete={deleteApp}
            rotating={rotate.isPending}
            onRotate={rotateKey}
          />
        )
      }
    >
      {app === undefined ? (
        implementer !== undefined && (
          <AppSetupChoice
            create={
              <CreateReviewerAppForm
                workspaceId={workspaceId}
                implementer={implementer}
                submitManifest={submitManifest}
              />
            }
            existing={<RegisterExistingReviewerAppForm workspaceId={workspaceId} implementer={implementer} />}
          />
        )
      ) : (
        <>
          {rotated?.slug === app.slug && <RotatedKeyNote app={rotated} />}
          {implementer === undefined && (
            <p className="m-0 text-sm">
              {`PR を出す App が無いため、今は使えません。同じ持ち主(${app.owner})で PR を出す App を登録すると、また使えるようになります。`}
            </p>
          )}
          {ownerMismatch && (
            <p className="m-0 text-sm">
              レビュー用の App は、今の App と持ち主が違うため使えません。登録を消して、作り直してください。
            </p>
          )}
          <div className="flex min-w-0 flex-col">
            <AppLink app={app} />
          </div>
          <InstallationList label="レビュー用の App のインストールの一覧" installations={reviewerInstallations} />
          {missing.map((i) => (
            <p key={i.id} className="m-0 text-xs text-ink-sub">
              {i.account} にはまだ入っていません
            </p>
          ))}
        </>
      )}
    </SettingsSection>
  );
}

// 既存のレビュー用の App の登録。レビュー用は Webhook を使わないので、Webhook には触らない。
// 持ち主が実装用の App と違えば、サーバが断る
function RegisterExistingReviewerAppForm({
  workspaceId,
  implementer,
}: {
  workspaceId: string;
  implementer: GitHubApp;
}) {
  const register = useRegisterExistingApp(workspaceId, "reviewer");
  return (
    <ExistingAppForm
      notes={[
        `PR を出す App と同じ持ち主(${implementer.owner})の App を選んでください`,
        "要る権限: Pull requests(読み書き)、Contents(読み取り)、Metadata(読み取り)",
      ]}
      pending={register.isPending}
      onSubmit={(input) => register.mutate(input)}
    />
  );
}

// レビュー用の App の作成: 名前だけを入れ、GitHub の作成の画面へ Manifest を送る。持ち主は実装用の App と同じ
function CreateReviewerAppForm({
  workspaceId,
  implementer,
  submitManifest,
}: {
  workspaceId: string;
  implementer: GitHubApp;
  submitManifest: SubmitManifest;
}) {
  const start = useStartReviewerApp(workspaceId);
  const [name, setName] = useState(() => defaultName(implementer.name));
  const tooLong = isAppNameTooLong(name);
  const ready = name.trim() !== "" && !tooLong;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!ready || start.isPending) return;
    start.mutate(name.trim(), { onSuccess: ({ url, manifest }) => submitManifest(url, manifest) });
  };

  return (
    <form onSubmit={submit} className="flex max-w-md flex-col gap-3">
      <TextField
        label="App の名前"
        value={name}
        onChange={(e) => setName(e.target.value)}
        error={tooLong ? `${maxAppNameLength} 文字まで` : undefined}
        autoComplete="off"
      />
      <p className="m-0 text-xs text-ink-sub">持ち主は {implementer.owner} になります</p>
      <Button type="submit" variant="primary" loading={start.isPending} disabled={!ready} className="self-start">
        レビュー用の App を作る
      </Button>
    </form>
  );
}
