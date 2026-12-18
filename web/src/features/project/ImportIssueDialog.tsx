import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useState } from "react";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { Select } from "../../ui/Select";
import { Spinner } from "../../ui/Spinner";
import { dateTimeText } from "../tasks/dates";
import { useWorkRepositories } from "./useWorkRepositories";

type GitHubIssue = components["schemas"]["GitHubIssue"];

type Props = {
  workspaceId: string;
  projectId: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  // 取り込んだタスク(と取り込み済みの行のリンク)を開く
  onOpenTask: (taskKey: string) => void;
};

// サーバの 400 の理由(英語の短い文言)を、利用者向けの案内に直す
const validationReasons: [reason: string, message: string][] = [
  ["github not configured", "このワークスペースは GitHub と連携していません。ワークスペースの設定で GitHub App を登録してください"],
  [
    "github issues permission not granted",
    "GitHub の App に Issues の読み取り権限がありません。GitHub の App の設定で Issues を Read-only にし、インストール先で新しい権限を承認してください",
  ],
  ["unknown repository", "このリポジトリを GitHub App から読めません。App のインストール先にリポジトリが入っているか確かめてください"],
  ["issues disabled", "このリポジトリは GitHub の Issues が無効です"],
  ["issue is not open", "この Issue は閉じられています"],
  ["issue is a pull request", "これはプルリクエストなので取り込めません"],
  ["unknown issue", "この Issue が見つかりません。一覧を読み直してください"],
];

function validationMessage(error: unknown): string | undefined {
  if (!(error instanceof ApiError) || error.status !== 400) return undefined;
  return validationReasons.find(([reason]) => error.message.includes(reason))?.[1];
}

function importFailedMessage(error: unknown): string {
  const known = validationMessage(error);
  if (known !== undefined) return known;
  if (error instanceof ApiError && error.status === 409) return "この Issue はすでに取り込まれています";
  if (error instanceof ApiError && error.status === 400) return `取り込めませんでした(${error.message})`;
  return "取り込めませんでした。時間をおいてもう一度試してください";
}

function listFailedMessage(error: unknown): string {
  return validationMessage(error) ?? "Issue を読み込めませんでした。時間をおいてもう一度試してください";
}

// プロジェクトの作業するリポジトリの開いている Issue を選び、タスクに取り込む
export function ImportIssueDialog(props: Props) {
  // 開くたびに選択を空から始める(閉じている間は描かない)
  return props.open ? <ImportIssueForm {...props} /> : null;
}

function ImportIssueForm({ workspaceId, projectId, onOpenChange, onOpenTask }: Props) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const repositories = useWorkRepositories(workspaceId, projectId);
  const [chosenRepoId, setChosenRepoId] = useState<string | undefined>(undefined);
  const [issueNumber, setIssueNumber] = useState<number | undefined>(undefined);

  const repos = repositories.data ?? [];
  // 1 件ならそれを使い、複数なら選んだもの(未選択は先頭)
  const repo = repos.find((r) => r.id === chosenRepoId) ?? repos[0];
  const repoId = repo?.id;

  const issues = useQuery({
    queryKey: ["work-repository-issues", workspaceId, projectId, repoId],
    enabled: repoId !== undefined,
    queryFn: async () => {
      const { data } = await api.GET(
        "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}/issues",
        { params: { path: { workspaceId, projectId, repositoryId: repoId! } } },
      );
      if (data === undefined) throw new Error("empty issues response");
      return data;
    },
  });

  const importIssue = useMutation({
    mutationFn: async (vars: { workRepositoryId: string; issueNumber: number }) => {
      const { data } = await api.POST("/api/workspaces/{workspaceId}/projects/{projectId}/issue-imports", {
        params: { path: { workspaceId, projectId } },
        body: vars,
      });
      if (data === undefined) throw new Error("empty import response");
      return data;
    },
    onSuccess: async (task) => {
      await Promise.all([
        queryClient.invalidateQueries({ queryKey: ["work-repository-issues", workspaceId, projectId, repoId] }),
        queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, projectId] }),
      ]);
      onOpenChange(false);
      onOpenTask(task.key);
    },
  });

  const canSubmit = repoId !== undefined && issueNumber !== undefined && !importIssue.isPending;

  let body;
  if (repositories.isPending) {
    body = <Spinner />;
  } else if (repositories.isError) {
    body = <p role="alert" className="m-0 text-xs text-danger-ink">作業リポジトリを読み込めませんでした</p>;
  } else if (repo === undefined) {
    body = (
      <p className="m-0 text-ink-sub">プロジェクトの設定で作業リポジトリを登録すると、Issue を取り込めます</p>
    );
  } else {
    body = (
      <div className="flex flex-col gap-3">
        {repos.length > 1 && (
          <Select
            label="リポジトリ"
            value={repo.id}
            onValueChange={(id) => {
              setChosenRepoId(id);
              setIssueNumber(undefined);
              importIssue.reset();
            }}
            options={repos.map((r) => ({ value: r.id, label: r.fullName }))}
          />
        )}
        {issues.isPending ? (
          <Spinner />
        ) : issues.isError ? (
          <p role="alert" className="m-0 text-xs text-danger-ink">
            {listFailedMessage(issues.error)}
          </p>
        ) : issues.data.length === 0 ? (
          <p className="m-0 text-ink-sub">取り込める Issue はありません</p>
        ) : (
          <ul
            role="radiogroup"
            aria-label="Issue"
            className="m-0 flex max-h-80 list-none flex-col overflow-auto rounded-card border border-line p-0"
          >
            {issues.data.map((issue) => (
              <IssueRow
                key={issue.number}
                issue={issue}
                workspaceId={workspaceId}
                selected={issueNumber === issue.number}
                onSelect={() => {
                  setIssueNumber(issue.number);
                  importIssue.reset();
                }}
                onOpenTask={onOpenTask}
              />
            ))}
          </ul>
        )}
      </div>
    );
  }

  return (
    <Dialog
      open
      onOpenChange={onOpenChange}
      title="Issue から取り込む"
      footer={
        <>
          {importIssue.isError && (
            <p role="alert" className="m-0 mr-auto self-center text-xs text-danger-ink">
              {importFailedMessage(importIssue.error)}
            </p>
          )}
          {repo !== undefined && (
            <Button
              variant="primary"
              disabled={!canSubmit}
              loading={importIssue.isPending}
              onClick={() => importIssue.mutate({ workRepositoryId: repo.id, issueNumber: issueNumber! })}
            >
              取り込む
            </Button>
          )}
        </>
      }
    >
      {body}
    </Dialog>
  );
}

function IssueRow({
  issue,
  workspaceId,
  selected,
  onSelect,
  onOpenTask,
}: {
  issue: GitHubIssue;
  workspaceId: string;
  selected: boolean;
  onSelect: () => void;
  onOpenTask: (taskKey: string) => void;
}) {
  return (
    <li className="border-b border-line-soft last:border-b-0">
      <label className="flex min-h-11 items-start gap-2.5 px-3 py-2 has-[:disabled]:text-ink-sub">
        <input
          type="radio"
          name="issue"
          checked={selected}
          disabled={issue.imported}
          onChange={onSelect}
          className="mt-1"
        />
        <span className="flex min-w-0 flex-1 flex-col gap-0.5">
          <span className="font-medium">
            <span className="text-ink-sub tabular-nums">#{issue.number}</span> {issue.title}
          </span>
          <span className="text-xs text-ink-sub">
            {issue.author} ・ {dateTimeText(issue.createdAt)}
          </span>
        </span>
        {issue.imported &&
          (issue.importedTaskKey !== undefined ? (
            <a
              href={`/w/${workspaceId}/tasks/${issue.importedTaskKey}`}
              onClick={(e) => spaClick(e, () => onOpenTask(issue.importedTaskKey!))}
              className="shrink-0 text-xs tabular-nums"
            >
              {issue.importedTaskKey}
            </a>
          ) : (
            <span className="shrink-0 text-xs">取り込み済み</span>
          ))}
      </label>
    </li>
  );
}
