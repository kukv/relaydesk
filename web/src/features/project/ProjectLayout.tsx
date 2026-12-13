import { FolderX } from "lucide-react";
import type { ReactNode } from "react";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { StatusIcon } from "../../ui/StatusIcon";
import { Tabs } from "../../ui/Tabs";
import { isProjectGone, useProject, useUnarchiveProject } from "./useProject";
import type { Project } from "./useProjects";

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

/** プロジェクト・マイルストーンのステータスの表示名(固定の 4 つ)。 */
export const projectStatusLabels: Record<Project["status"], string> = {
  not_started: "ToDo",
  in_progress: "In Progress",
  done: "Done",
  canceled: "Cancel",
};

// ステータスのアイコンの色。固定の 4 状態なので既存の色トークンを使う(ToDo・Cancel は無彩色)
const projectStatusColors: Record<Project["status"], string> = {
  not_started: "text-ink-sub",
  in_progress: "text-warning",
  done: "text-success",
  canceled: "text-ink-sub",
};

/**
 * ステータスのアイコン。色は状態ごとの色クラス(projectStatusColors)を文字色に当て、アイコンは currentColor で描く。
 * 隣にステータスの文字が無い所では label を付け、読み上げと hover で名前を出す(既定は読み上げない)。
 */
export function ProjectStatusIcon({
  status,
  size,
  label,
}: {
  status: Project["status"];
  size?: 14 | 16;
  label?: boolean;
}) {
  const labelProps = label
    ? { role: "img", "aria-label": projectStatusLabels[status], title: projectStatusLabels[status] }
    : { "aria-hidden": true as const };
  return (
    <span {...labelProps} className={`flex ${projectStatusColors[status]}`}>
      <StatusIcon category={status} color="currentColor" size={size ?? 14} decorative />
    </span>
  );
}

/** 期間の文字(`2026/12/01 – 2027/01/31`)。どちらも無ければ undefined。 */
export function periodText(start: string | undefined, end: string | undefined): string | undefined {
  if (start === undefined && end === undefined) return undefined;
  const day = (s: string | undefined) => s?.replaceAll("-", "/") ?? "";
  return `${day(start)} – ${day(end)}`.trim();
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
// 設定のタブはオーナーにだけ出す(権限の表)
export function ProjectLayout({ workspaceId, projectId, tab, onSelectTab, children }: Props) {
  const query = useProject(workspaceId, projectId);
  // 取り直しの失敗で前の値が残っても、見られなくなった(404)なら出さない
  const gone = query.isError && isProjectGone(query.error);
  const project = gone ? undefined : query.data;

  if (query.isPending) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  if (query.isError && !gone && project === undefined) {
    return (
      <ErrorState
        message="プロジェクトを読み込めませんでした"
        onRetry={() => void query.refetch()}
        retrying={query.isFetching}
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

  const when = periodText(project.startDate, project.endDate);
  const tabs = projectTabs.filter((t) => t.value !== "settings" || project.myRole === "owner");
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
            <ProjectStatusIcon status={project.status} />
            {projectStatusLabels[project.status]}
          </Chip>
        </div>
        {project.archived && (
          <ArchivedBanner workspaceId={workspaceId} projectId={projectId} canUnarchive={project.myRole === "owner"} />
        )}
        {/* スマホはタブをタップ対象 44px にし(Ruling 6: 部品でなく画面側で取る)、折り返さず横にスクロールさせる */}
        <nav
          aria-label="プロジェクトの画面"
          className="overflow-x-auto [&_a]:shrink-0 [&_a]:whitespace-nowrap max-[839px]:[&_a]:flex max-[839px]:[&_a]:min-h-11 max-[839px]:[&_a]:items-center"
        >
          <Tabs
            value={tab}
            onSelect={(v) => onSelectTab(v as ProjectTab)}
            items={tabs.map((t) => ({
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

// アーカイブ済みの帯。解除できるのはオーナーだけ
function ArchivedBanner({
  workspaceId,
  projectId,
  canUnarchive,
}: {
  workspaceId: string;
  projectId: string;
  canUnarchive: boolean;
}) {
  const unarchive = useUnarchiveProject(workspaceId, projectId);
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 rounded-card border border-line bg-surface px-3 py-2 text-sm text-ink-sub">
      <span>このプロジェクトはアーカイブされています</span>
      {canUnarchive && (
        <Button variant="secondary" loading={unarchive.isPending} onClick={() => unarchive.mutate()}>
          解除
        </Button>
      )}
    </div>
  );
}
