import { useMutation } from "@tanstack/react-query";
import { CircleCheck, CircleDashed, CircleX, MoreHorizontal } from "lucide-react";
import { useId } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Badge } from "../../ui/Badge";
import { cx } from "../../ui/cx";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { useGithubIntegration } from "../settings/useSettings";
import { pullRequestStates } from "../tasks/PullRequestBadge";
import type { Task } from "../tasks/view";
import { useInvalidatePullRequests, usePullRequests, type PullRequest } from "./useTask";

// 詳細の「プルリクエスト」(子タスクと関連の間)。行は「リポジトリ #番号 タイトル」と状態・レビュー・CI の印で、
// リンクは GitHub を新しいタブで開く。紐づけ・外しはタスクを書ける人(owner・participant)だけ。
// GitHub 連携が無効(または有無の読み込み中)か、紐づいた PR が無ければ節ごと出さない。
// 紐づけは「その他の操作」(TaskPage)から LinkPullRequestDialog で行う

type Props = {
  workspaceId: string;
  task: Task;
  canEdit: boolean;
};

const reviews = {
  approved: { label: "承認", className: "text-success-ink", Icon: CircleCheck },
  changes_requested: { label: "変更の要求", className: "text-danger-ink", Icon: CircleX },
};

const checks = {
  success: { label: "成功", className: "text-success-ink", Icon: CircleCheck },
  failure: { label: "失敗", className: "text-danger-ink", Icon: CircleX },
  pending: { label: "実行中", className: "text-warning-ink", Icon: CircleDashed },
};

export function pullRequestFailedMessage(error: unknown): string {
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
          items={[{ label: "外す", danger: true, onSelect: onUnlink }]}
        />
      )}
    </li>
  );
}

export function PullRequestsSection({ workspaceId, task, canEdit }: Props) {
  const integration = useGithubIntegration(workspaceId).data;
  if (integration?.enabled !== true) return null;
  return <PullRequestsList workspaceId={workspaceId} task={task} canEdit={canEdit} />;
}

function PullRequestsList({ workspaceId, task, canEdit }: Props) {
  const { api } = useApp();
  const headingId = useId();
  const pullRequests = usePullRequests(workspaceId, task.id, true);
  const { refetchList, invalidate } = useInvalidatePullRequests(workspaceId, task);

  const unlink = useMutation({
    mutationFn: async (pr: PullRequest) => {
      await api.DELETE("/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests/{pullRequestId}", {
        params: { path: { workspaceId, taskId: task.id, pullRequestId: pr.id } },
      });
    },
    onSuccess: invalidate,
    onError: (error) => {
      refetchList();
      showNotice(pullRequestFailedMessage(error));
    },
  });

  const list = pullRequests.data ?? [];
  const failed = pullRequests.isError && pullRequests.data === undefined;
  // 紐づいた PR が無ければ(読み込み中も)節ごと出さない
  if (!failed && list.length === 0) return null;

  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-2">
      <div className="flex items-center gap-2.5">
        <h2 id={headingId} className="m-0 text-ui font-semibold">
          プルリクエスト
        </h2>
        {list.length > 0 && <span className="text-xs text-ink-sub tabular-nums">{list.length}</span>}
      </div>
      {/* 取り直しの失敗では、読めている一覧を残す */}
      {failed ? (
        <p className="m-0 text-xs text-ink-sub">PR を読み込めませんでした</p>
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
