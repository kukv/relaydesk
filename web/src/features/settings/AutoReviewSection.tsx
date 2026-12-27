import { useId, useState, type FormEvent } from "react";
import { Button } from "../../ui/Button";
import { ErrorState } from "../../ui/ErrorState";
import { Select } from "../../ui/Select";
import { SettingsSection } from "../../ui/Settings";
import { TextField } from "../../ui/TextField";
import { useAgentReviewSettings, useAgents, useUpdateAgentReviewSettings } from "./useSettings";

const title = "自動レビュー";
const description =
  "エージェントが出した PR を、CI が通った後に別のエージェントがレビューし、直すべき指摘があれば PR を出したエージェントが直します。自動のレビューは、直した後の確認を含めて 2 回までです。非公開プロジェクトでは、レビュー役を参加者に足してください。";

const none = "none";
const minLines = 1;
const maxLines = 100_000;
const range = "1〜100,000";
const num = (n: number) => n.toLocaleString("ja-JP");

/**
 * 自動レビュー: レビュー役のエージェントと、自動の 1 回目のレビューが見る PR の変更行数の上限。
 * 管理者は変えられ、そうでなければ読むだけ。レビュー用の App が無い間は、レビュー役を新しく選べない(「なし」と今のままは選べる)。
 */
export function AutoReviewSection({
  workspaceId,
  onNavigate,
}: {
  workspaceId: string;
  onNavigate?: (href: string) => void;
}) {
  const settings = useAgentReviewSettings(workspaceId);
  const agentList = useAgents(workspaceId);
  const agents = agentList.data?.agents ?? [];
  const update = useUpdateAgentReviewSettings(workspaceId);
  const noteId = useId();
  const [reviewerDraft, setReviewerDraft] = useState<string | undefined>();
  const [linesDraft, setLinesDraft] = useState<string | undefined>();
  if (settings.data === undefined) {
    if (!settings.isError) return null;
    return (
      <SettingsSection title={title} description={description}>
        <ErrorState
          message="自動レビューの設定を読み込めませんでした"
          onRetry={() => void settings.refetch()}
          retrying={settings.isFetching}
        />
      </SettingsSection>
    );
  }
  const current = settings.data;
  const currentReviewer = current.reviewerAgentId ?? none;
  // 決まったレビュー役が一覧に見つからないとき(一覧が読み込み中・失敗、または一覧に無い)の名前の代わり
  const unknownName =
    agentList.data === undefined ? (agentList.isError ? "名前を読み込めません" : "読み込み中") : "不明なエージェント";
  const reviewerName =
    current.reviewerAgentId === undefined
      ? "なし"
      : (agents.find((a) => a.id === current.reviewerAgentId)?.displayName ?? unknownName);
  if (!current.canManage) {
    return (
      <SettingsSection title={title} description={description}>
        <dl className="m-0 flex flex-col gap-2">
          <div className="flex flex-wrap gap-x-3">
            <dt className="text-ui text-ink-sub">レビュー役</dt>
            <dd className="m-0 text-ui">{reviewerName}</dd>
          </div>
          <div className="flex flex-wrap gap-x-3">
            <dt className="text-ui text-ink-sub">変更の行数の上限</dt>
            <dd className="m-0 text-ui">{`${num(current.maxLines)} 行`}</dd>
          </div>
        </dl>
      </SettingsSection>
    );
  }
  const githubHref = `/w/${workspaceId}/settings/github`;
  const reviewer = reviewerDraft ?? currentReviewer;
  const text = (linesDraft ?? String(current.maxLines)).trim();
  const lines = /^\d+$/.test(text) ? Number(text) : NaN;
  const linesOk = lines >= minLines && lines <= maxLines;
  const changed = reviewer !== currentReviewer || lines !== current.maxLines;
  const options = [
    { value: none, label: "なし" },
    // 一覧に見つからないレビュー役は、その名前で選択肢に残す(欄を空にせず、保存しても変わらない)
    ...(current.reviewerAgentId !== undefined && !agents.some((a) => a.id === current.reviewerAgentId)
      ? [{ value: current.reviewerAgentId, label: reviewerName }]
      : []),
    ...agents.map((a) => ({
      value: a.id,
      label: `${a.displayName}(@${a.name})`,
      // レビュー用の App が無い間は、今のレビュー役のほかは選べない
      disabled: !current.reviewerAppRegistered && a.id !== current.reviewerAgentId,
    })),
  ];
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (!linesOk || !changed) return;
    const body = { maxLines: lines, ...(reviewer === none ? {} : { reviewerAgentId: reviewer }) };
    update.mutate(body, {
      onSuccess: () => {
        setReviewerDraft(undefined);
        setLinesDraft(undefined);
      },
    });
  };
  return (
    <SettingsSection title={title} description={description}>
      {/* 欄の下に hint・error が出ても、ボタンは入力欄の高さに揃える(mt-5 = 欄のラベルの高さ 16px + 間隔 4px) */}
      <form onSubmit={submit} className="flex flex-wrap items-start gap-2">
        <div className="w-60">
          <Select
            label="レビュー役"
            hint="なし = 自動レビューをしない"
            value={reviewer}
            options={options}
            describedBy={current.reviewerAppRegistered ? undefined : noteId}
            onValueChange={setReviewerDraft}
          />
        </div>
        <TextField
          label="変更の行数の上限"
          hint={`追加と削除の合計(${range})`}
          error={linesOk ? undefined : `${range} の整数で入力してください`}
          inputMode="numeric"
          value={linesDraft ?? String(current.maxLines)}
          onChange={(e) => setLinesDraft(e.target.value)}
          autoComplete="off"
        />
        <Button type="submit" variant="primary" className="mt-5" loading={update.isPending} disabled={!linesOk || !changed}>
          保存
        </Button>
      </form>
      {!current.reviewerAppRegistered && (
        <p id={noteId} className="m-0 text-ui text-ink-sub">
          先に{" "}
          <a
            href={githubHref}
            className="text-accent underline"
            onClick={(e) => {
              if (onNavigate === undefined) return;
              e.preventDefault();
              onNavigate(githubHref);
            }}
          >
            GitHub 連携
          </a>
          でレビュー用の App を作ってください
        </p>
      )}
    </SettingsSection>
  );
}
