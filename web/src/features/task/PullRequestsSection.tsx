import { useMutation, useQueryClient } from "@tanstack/react-query";
import { CircleCheck, CircleDashed, CircleX, MoreHorizontal, Plus } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { cx } from "../../ui/cx";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { Popover } from "../../ui/Popover";
import { TextField } from "../../ui/TextField";
import { useGithubIntegration } from "../settings/useSettings";
import { pullRequestStates } from "../tasks/PullRequestBadge";
import type { Task } from "../tasks/view";
import { usePullRequests, type PullRequest } from "./useTask";

// 詳細の「プルリクエスト」(子タスクと関連の間)。行は「リポジトリ #番号 タイトル」と状態・レビュー・CI の印で、
// リンクは GitHub を新しいタブで開く。紐づけ・外しはタスクを書ける人(owner・participant)だけ。
// GitHub 連携が無効(または有無の読み込み中)なら節ごと出さない。PR の URL の入力は、ワークスペースに App があるときだけ出す

type Props = {
  workspaceId: string;
  task: Task;
  canEdit: boolean;
};

const badURL = "この URL の PR を紐づけられません。GitHub App を入れたアカウントの PR の URL を入れてください";

const reviews = {
  approved: { label: "承認", className: "text-success-ink", Icon: CircleCheck },
  changes_requested: { label: "変更の要求", className: "text-danger-ink", Icon: CircleX },
};

const checks = {
  success: { label: "成功", className: "text-success-ink", Icon: CircleCheck },
  failure: { label: "失敗", className: "text-danger-ink", Icon: CircleX },
  pending: { label: "実行中", className: "text-warning-ink", Icon: CircleDashed },
};

function failedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 403) return "PR の紐づけを変える権限がありません";
  if (error instanceof ApiError && error.status === 404) return "この PR は見られなくなりました";
  return "PR の紐づけを変えられませんでした。時間をおいてもう一度試してください";
}

// 状態・レビュー・CI の印。読み上げでは何の印かを前に付ける
function Mark({
  what,
  mark,
}: {
  what: string;
  mark: { label: string; className: string; Icon: typeof CircleCheck };
}) {
  const { label, className, Icon } = mark;
  return (
    <span className={cx("flex shrink-0 items-center gap-1 text-xs", className)}>
      <Icon aria-hidden="true" className="size-3.5" strokeWidth={2} />
      <span className="sr-only">{what} </span>
      {label}
    </span>
  );
}

function PullRequestRow({
  pr,
  canEdit,
  onUnlink,
}: {
  pr: PullRequest;
  canEdit: boolean;
  onUnlink: () => void;
}) {
  const name = `${pr.repository} #${pr.number}`;
  return (
    // スマホは行・メニューのボタンをタップ対象 44px にする
    <li className="flex min-h-11 flex-wrap items-center gap-x-2.5 gap-y-1 border-b border-line-soft px-3 py-1 last:border-b-0 min-[840px]:min-h-9">
      <a
        href={pr.url}
        target="_blank"
        rel="noreferrer"
        // スマホは印とメニューを次の行に回し、題名の幅を残す。リンクもタップ対象 44px にする
        className="flex min-w-0 flex-1 items-center gap-2 self-stretch text-ink max-[839px]:min-h-11 max-[839px]:basis-full"
      >
        <span className="shrink-0 text-ink-sub tabular-nums">{name}</span>{" "}
        <span className="truncate font-medium">{pr.title}</span>
      </a>
      {pr.kind === "refs" && <Badge tone="neutral">参照</Badge>}
      <Mark what="状態" mark={pullRequestStates[pr.state]} />
      {pr.review !== "none" && <Mark what="レビュー" mark={reviews[pr.review]} />}
      {pr.ci !== "none" && <Mark what="CI" mark={checks[pr.ci]} />}
      {canEdit && (
        <Menu
          trigger={
            <IconButton
              size="sm"
              label={`${name} のメニュー`}
              className="max-[839px]:size-11"
              icon={<MoreHorizontal aria-hidden="true" className="size-3.5" strokeWidth={2} />}
            />
          }
          items={[{ label: "紐づけを外す", danger: true, onSelect: onUnlink }]}
        />
      )}
    </li>
  );
}

// 「PR を紐づける」の URL の入力。400 は入力欄の下に文を出し、入力を残す
function LinkForm({ pending, error, onSubmit }: { pending: boolean; error?: string; onSubmit: (url: string) => void }) {
  const [url, setUrl] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (url.trim() !== "") onSubmit(url.trim());
  };
  return (
    <form onSubmit={submit} className="flex flex-col gap-2 p-2">
      <TextField
        label="PR の URL"
        value={url}
        onChange={(e) => setUrl(e.target.value)}
        placeholder="https://github.com/owner/repo/pull/1"
        error={error}
        autoFocus
      />
      <Button type="submit" variant="primary" size="sm" loading={pending} disabled={url.trim() === ""} className="self-end">
        紐づける
      </Button>
    </form>
  );
}

export function PullRequestsSection({ workspaceId, task, canEdit }: Props) {
  const integration = useGithubIntegration(workspaceId).data;
  if (integration?.enabled !== true) return null;
  return (
    <PullRequestsList
      workspaceId={workspaceId}
      task={task}
      canEdit={canEdit}
      canLink={canEdit && integration.app !== undefined}
    />
  );
}

function PullRequestsList({ workspaceId, task, canEdit, canLink }: Props & { canLink: boolean }) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const headingId = useId();
  const pullRequests = usePullRequests(workspaceId, task.id, true);
  const [adding, setAdding] = useState(false);

  // 失敗したら(404 で消えていた等)、PR の一覧を取り直す
  const refetchList = () => void queryClient.invalidateQueries({ queryKey: ["pull-requests", workspaceId, task.id] });
  // PR の一覧・履歴と、一覧の印の数(タスク)が変わる
  const invalidate = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["pull-requests", workspaceId, task.id] }),
      queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, task.id] }),
      queryClient.invalidateQueries({ queryKey: ["task", workspaceId, task.id] }),
      queryClient.invalidateQueries({ queryKey: ["tasks", workspaceId, task.projectId] }),
    ]);

  const link = useMutation({
    mutationFn: async (url: string) => {
      await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests", {
        params: { path: { workspaceId, taskId: task.id } },
        body: { url },
      });
    },
    onSuccess: () => {
      setAdding(false);
      return invalidate();
    },
    onError: (error) => {
      refetchList();
      // 400 は入力欄に出す
      if (!(error instanceof ApiError && error.status === 400)) showNotice(failedMessage(error));
    },
  });

  const unlink = useMutation({
    mutationFn: async (pr: PullRequest) => {
      await api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests/{pullRequestId}", {
        params: { path: { workspaceId, taskId: task.id, pullRequestId: pr.id } },
      });
    },
    onSuccess: invalidate,
    onError: (error) => {
      refetchList();
      showNotice(failedMessage(error));
    },
  });

  const list = pullRequests.data ?? [];
  const linkError = link.error instanceof ApiError && link.error.status === 400 ? badURL : undefined;

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <div className="flex items-center gap-2.5">
        <h2 id={headingId} className="m-0 text-ui font-semibold">
          プルリクエスト
        </h2>
        {list.length > 0 && <span className="text-xs text-ink-sub tabular-nums">{list.length}</span>}
        <span className="flex-1" />
        {canLink && (
          <Popover
            label="PR を紐づける"
            open={adding}
            onOpenChange={(open) => {
              setAdding(open);
              // 閉じたら前の失敗の文を残さない
              if (!open) link.reset();
            }}
            trigger={
              <Button variant="ghost" size="sm">
                <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
                PR を紐づける
              </Button>
            }
          >
            <LinkForm pending={link.isPending} error={linkError} onSubmit={(url) => link.mutate(url)} />
          </Popover>
        )}
      </div>
      {/* 取り直しの失敗では、読めている一覧を残す */}
      {pullRequests.isError && pullRequests.data === undefined ? (
        <p className="m-0 text-xs text-ink-sub">PR を読み込めませんでした</p>
      ) : list.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">{pullRequests.isPending ? "読み込み中…" : "紐づいた PR はありません"}</p>
      ) : (
        <ul className="m-0 list-none overflow-hidden rounded-card border border-line p-0">
          {list.map((pr) => (
            <PullRequestRow key={pr.id} pr={pr} canEdit={canEdit} onUnlink={() => unlink.mutate(pr)} />
          ))}
        </ul>
      )}
    </section>
  );
}
