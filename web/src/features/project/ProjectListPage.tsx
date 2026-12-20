import { ChevronDown, ChevronRight, FolderKanban, Lock, Plus } from "lucide-react";
import { useState } from "react";
import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { useMyRole } from "../workspace/useMembers";
import { CreateProjectDialog } from "./CreateProjectDialog";
import { ProjectStatusIcon } from "./ProjectLayout";
import { activeProjects, useProjects, type Project } from "./useProjects";

/**
 * プロジェクトの一覧。スマホの下部メニューの「プロジェクト」の行き先(広い画面はサイドメニューに並ぶ)。
 * スマホにはサイドメニューの + が無いので、作成の入口もここに置く(admin と member だけ。権限の表)。
 * `archived` なら、サイドメニューの「アーカイブ済み」の行き先として、アーカイブ済みのプロジェクトだけを並べる。
 */
export function ProjectListPage({
  workspaceId,
  archived: archivedOnly = false,
  onOpenProject,
}: {
  workspaceId: string;
  archived?: boolean;
  onOpenProject: (projectId: string) => void;
}) {
  const projects = useProjects(workspaceId);
  const myRole = useMyRole(workspaceId);
  const canCreate = myRole === "admin" || myRole === "member";
  const [creating, setCreating] = useState(false);
  const [showArchived, setShowArchived] = useState(false);
  const all = projects.data ?? [];
  const active = activeProjects(all);
  const archived = all.filter((p) => p.archived);
  if (archivedOnly) {
    return (
      <div className="flex flex-col gap-4 p-4 min-[840px]:p-6">
        <h1 className="m-0 text-lg font-semibold">アーカイブ済みのプロジェクト</h1>
        {projects.isPending ? (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        ) : projects.isError ? (
          <ErrorState
            message="プロジェクトを読み込めませんでした"
            onRetry={() => void projects.refetch()}
            retrying={projects.isFetching}
          />
        ) : archived.length === 0 ? (
          <EmptyState
            icon={<FolderKanban aria-hidden="true" className="size-7" strokeWidth={1.6} />}
            title="アーカイブ済みのプロジェクトはありません"
            description="アーカイブしたプロジェクトが、ここに並びます"
          />
        ) : (
          <ProjectList workspaceId={workspaceId} projects={archived} onOpenProject={onOpenProject} />
        )}
      </div>
    );
  }
  return (
    <div className="flex flex-col gap-4 p-4 min-[840px]:p-6">
      <div className="flex items-center justify-between gap-3">
        <h1 className="m-0 text-lg font-semibold">プロジェクト</h1>
        {canCreate && (
          <Button variant="primary" className="min-h-11 min-[840px]:min-h-0" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="size-4" strokeWidth={2} />
            新規プロジェクト
          </Button>
        )}
      </div>
      {projects.isPending ? (
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      ) : projects.isError ? (
        <ErrorState
          message="プロジェクトを読み込めませんでした"
          onRetry={() => void projects.refetch()}
          retrying={projects.isFetching}
        />
      ) : all.length === 0 ? (
        <EmptyState
          icon={<FolderKanban aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="見られるプロジェクトはありません"
          description="プロジェクトに参加すると、ここに並びます"
        />
      ) : (
        <>
          {active.length > 0 && (
            <ProjectList workspaceId={workspaceId} projects={active} onOpenProject={onOpenProject} />
          )}
          {archived.length > 0 && (
            <>
              <Button
                variant="ghost"
                size="sm"
                aria-expanded={showArchived}
                onClick={() => setShowArchived(!showArchived)}
                // スマホはタップ対象を 44px にする
                className="min-h-11 self-start min-[840px]:min-h-0"
              >
                {showArchived ? (
                  <ChevronDown aria-hidden="true" className="size-3.5" strokeWidth={2} />
                ) : (
                  <ChevronRight aria-hidden="true" className="size-3.5" strokeWidth={2} />
                )}
                アーカイブ済み({archived.length})
              </Button>
              {showArchived && (
                <ProjectList workspaceId={workspaceId} projects={archived} onOpenProject={onOpenProject} />
              )}
            </>
          )}
        </>
      )}
      <CreateProjectDialog
        workspaceId={workspaceId}
        open={creating}
        onOpenChange={setCreating}
        onCreated={(p) => onOpenProject(p.id)}
      />
    </div>
  );
}

function ProjectList({
  workspaceId,
  projects,
  onOpenProject,
}: {
  workspaceId: string;
  projects: Project[];
  onOpenProject: (projectId: string) => void;
}) {
  return (
    <ul className="m-0 flex list-none flex-col overflow-hidden rounded-card border border-line bg-surface p-0">
      {projects.map((p) => (
        <li key={p.id} className="border-b border-line-soft last:border-b-0">
          <a
            href={`/w/${workspaceId}/projects/${p.id}/tasks`}
            onClick={(e) => spaClick(e, () => onOpenProject(p.id))}
            className="flex min-h-11 items-center gap-2.5 px-3 py-2 text-ink hover:bg-ink/4 focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-accent"
          >
            <ProjectStatusIcon status={p.status} label />
            <span className="text-xs text-ink-sub tabular-nums">{p.key}</span>
            <span className="min-w-0 flex-1 truncate font-medium">{p.name}</span>
            {p.visibility === "private" && (
              <Lock role="img" aria-label="非公開" className="size-3 shrink-0 text-ink-sub" strokeWidth={2} />
            )}
          </a>
        </li>
      ))}
    </ul>
  );
}
