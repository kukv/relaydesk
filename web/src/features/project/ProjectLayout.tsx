import { FolderX } from "lucide-react";
import type { ReactNode } from "react";
import { Chip } from "../../ui/Chip";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { StatusIcon } from "../../ui/StatusIcon";
import { Tabs } from "../../ui/Tabs";
import { useProjects, type Project } from "./useProjects";

/** プロジェクトの画面のタブ(URL の $tab)。並びは見本 Main.dc.html のとおり。 */
export const projectTabs = [
  { value: "overview", label: "概要" },
  { value: "tasks", label: "タスク" },
  { value: "milestones", label: "マイルストーン" },
  { value: "workflow", label: "ワークフロー" },
  { value: "context", label: "コンテキスト" },
  { value: "settings", label: "設定" },
] as const;

export type ProjectTab = (typeof projectTabs)[number]["value"];

export function isProjectTab(v: string): v is ProjectTab {
  return projectTabs.some((t) => t.value === v);
}

const statusLabels: Record<Project["status"], string> = {
  not_started: "未着手",
  in_progress: "進行中",
  done: "完了",
  canceled: "キャンセル",
};

function period(p: Project): string | undefined {
  if (p.startDate === undefined && p.endDate === undefined) return undefined;
  const day = (s: string | undefined) => s?.replaceAll("-", "/") ?? "";
  return `${day(p.startDate)} – ${day(p.endDate)}`.trim();
}

type Props = {
  workspaceId: string;
  projectId: string;
  tab: ProjectTab;
  // タブを選んだとき(画面は router の navigate を渡して SPA 内で遷移する)
  onSelectTab: (tab: ProjectTab) => void;
  // 選んだタブの中身
  children: ReactNode;
};

// プロジェクトの画面の枠: 見出し(名前・キーと期間・ステータス)とタブ。中身は children。
// プロジェクトは一覧(useProjects。サイドメニューと同じキャッシュ)から引く
export function ProjectLayout({ workspaceId, projectId, tab, onSelectTab, children }: Props) {
  const projects = useProjects(workspaceId);
  const project = projects.data?.find((p) => p.id === projectId);

  if (projects.isPending) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  if (projects.isError) {
    return (
      <ErrorState
        message="プロジェクトを読み込めませんでした"
        onRetry={() => void projects.refetch()}
        retrying={projects.isFetching}
      />
    );
  }
  if (project === undefined) {
    return (
      <div className="p-4 min-[840px]:p-6">
        <EmptyState
          icon={<FolderX aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="このプロジェクトは見られません"
          description="非公開になったか、参加者から外れた可能性があります"
        />
      </div>
    );
  }

  const when = period(project);
  return (
    // スマホは右下の作成ボタンに最後の行が隠れないよう、下を空ける
    <div className="flex flex-col gap-3.5 px-3 pt-3 pb-24 min-[840px]:px-6 min-[840px]:pt-4 min-[840px]:pb-7">
      <header className="flex flex-col gap-2.5">
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex flex-wrap items-baseline gap-2.5">
            <h1 className="m-0 text-lg font-semibold">{project.name}</h1>
            <span className="text-xs text-ink-sub tabular-nums">
              {project.key}
              {when && ` · ${when}`}
            </span>
          </div>
          <Chip>
            <span aria-hidden="true" className="flex text-ink-sub">
              <StatusIcon category={project.status} color="currentColor" size={14} />
            </span>
            {statusLabels[project.status]}
          </Chip>
        </div>
        <nav aria-label="プロジェクトの画面" className="overflow-x-auto">
          <Tabs
            value={tab}
            onSelect={(v) => onSelectTab(v as ProjectTab)}
            items={projectTabs.map((t) => ({
              value: t.value,
              label: t.label,
              href: `/w/${workspaceId}/projects/${projectId}/${t.value}`,
            }))}
          />
        </nav>
      </header>
      {children}
    </div>
  );
}
