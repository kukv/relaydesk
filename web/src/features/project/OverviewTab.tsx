import type { ReactNode } from "react";
import { Avatar } from "../../ui/Avatar";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { useTeams } from "../tasks/useTasks";
import { useMembers } from "../workspace/useMembers";
import { participantName } from "./participants";
import { periodText, ProjectStatusIcon, projectStatusLabels } from "./ProjectLayout";
import { useProject } from "./useProject";

type Props = { workspaceId: string; projectId: string };

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex min-h-10 items-center gap-3 border-b border-line-soft px-3 py-2 last:border-b-0">
      <dt className="w-24 shrink-0 text-xs text-ink-sub">{term}</dt>
      <dd className="m-0 flex min-w-0 flex-1 flex-wrap items-center gap-2 text-ui">{children}</dd>
    </div>
  );
}

/** プロジェクトの「概要」タブ: 説明と、ステータス・期間・オーナー・公開範囲・参加者。変えるのは設定のタブ。 */
export function OverviewTab({ workspaceId, projectId }: Props) {
  // プロジェクトが見られない・読み込めないときは枠(ProjectLayout)が伝える
  const project = useProject(workspaceId, projectId).data;
  const membersQuery = useMembers(workspaceId);
  const teamsQuery = useTeams(workspaceId);
  const members = membersQuery.data;
  const teams = teamsQuery.data;
  const failed = [membersQuery, teamsQuery].filter((q) => q.isError && q.data === undefined);
  if (failed.length > 0) {
    return (
      <ErrorState
        message="概要を読み込めませんでした"
        onRetry={() => failed.forEach((q) => void q.refetch())}
        retrying={failed.some((q) => q.isFetching)}
      />
    );
  }
  if (project === undefined || members === undefined || teams === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const owner = participantName({ kind: "user", id: project.ownerId }, members, teams);
  return (
    <div className="flex max-w-3xl flex-col gap-4">
      {project.description.trim() === "" ? (
        <p className="m-0 text-sm text-ink-sub">説明はまだありません</p>
      ) : (
        <p className="m-0 text-sm whitespace-pre-wrap">{project.description}</p>
      )}
      <dl className="m-0 rounded-card border border-line bg-surface">
        <Row term="ステータス">
          <span className="inline-flex items-center gap-1.5">
            <ProjectStatusIcon status={project.status} />
            {projectStatusLabels[project.status]}
          </span>
        </Row>
        <Row term="期間">{periodText(project.startDate, project.endDate) ?? "—"}</Row>
        <Row term="オーナー">{owner}</Row>
        <Row term="公開範囲">{project.visibility === "public" ? "公開" : "非公開"}</Row>
        {project.visibility === "private" && (
          <Row term="参加者">
            {project.participants.map((p) => {
              const name = participantName(p, members, teams);
              return (
                <span key={`${p.kind}:${p.id}`} className="inline-flex items-center gap-1.5">
                  <Avatar kind={p.kind} name={name} size="sm" />
                  {name}
                </span>
              );
            })}
          </Row>
        )}
      </dl>
    </div>
  );
}
