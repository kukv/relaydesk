import { Pencil } from "lucide-react";
import { useState, type ReactNode } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { Spinner } from "../../ui/Spinner";
import { CellButton } from "../../ui/Table";
import { TextArea } from "../../ui/TextArea";
import { DateField } from "../task/PropertyEditor";
import { useTeams } from "../tasks/useTasks";
import { useMembers } from "../workspace/useMembers";
import { participantName } from "./participants";
import { periodText, ProjectStatusIcon, projectStatusLabels } from "./ProjectLayout";
import { projectPatch, useProject, useUpdateProject, type ProjectPatchBody } from "./useProject";
import type { Project } from "./useProjects";

type Props = { workspaceId: string; projectId: string };

function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className="flex min-h-10 items-center gap-3 border-b border-line-soft px-3 py-2 last:border-b-0">
      <dt className="w-24 shrink-0 text-xs text-ink-sub">{term}</dt>
      <dd className="m-0 flex min-w-0 flex-1 flex-wrap items-center gap-2 text-ui">{children}</dd>
    </div>
  );
}

/** プロジェクトの「概要」タブ: 説明と、ステータス・期間・オーナー・公開範囲・参加者。オーナーはステータス・期間・説明をここで変えられる。 */
export function OverviewTab({ workspaceId, projectId }: Props) {
  // プロジェクトが見られない・読み込めないときは枠(ProjectLayout)が伝える
  const project = useProject(workspaceId, projectId).data;
  const update = useUpdateProject(workspaceId, projectId);
  const [draft, setDraft] = useState<string | null>(null);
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
  // 保存の応答がキャッシュに届く前に次の保存をすると、古い値を載せた全置換 PATCH が前の変更を戻すので、保存中は他の入力を止める
  const canEdit = project.myRole === "owner";
  const save = (change: Partial<ProjectPatchBody>, onSuccess?: () => void) =>
    update.mutate(projectPatch(project, change), { onSuccess });
  const statusView = (
    <span className="inline-flex items-center gap-1.5">
      <ProjectStatusIcon status={project.status} />
      {projectStatusLabels[project.status]}
    </span>
  );
  const owner = participantName({ kind: "user", id: project.ownerId }, members, teams);
  return (
    <div className="flex flex-col gap-4 min-[840px]:flex-row min-[840px]:items-start">
      <div className="flex min-w-0 flex-1 flex-col gap-4">
        {draft === null ? (
          <div className="flex items-start gap-2">
            {project.description.trim() === "" ? (
              <p className="m-0 flex-1 text-sm text-ink-sub">説明はまだありません</p>
            ) : (
              <p className="m-0 flex-1 text-sm whitespace-pre-wrap">{project.description}</p>
            )}
            {canEdit && (
              <IconButton
                size="sm"
                label="説明を編集"
                onClick={() => setDraft(project.description)}
                icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
              />
            )}
          </div>
        ) : (
          <>
            <TextArea
              label="説明"
              hideLabel
              autoFocus
              rows={4}
              value={draft}
              onChange={(e) => setDraft(e.target.value)}
            />
            <div className="flex justify-end gap-2">
              <Button variant="secondary" size="sm" onClick={() => setDraft(null)}>
                キャンセル
              </Button>
              <Button
                variant="primary"
                size="sm"
                loading={update.isPending}
                onClick={() => {
                  if (draft === project.description) setDraft(null);
                  // 保存して取り直した後に表示へ戻す(失敗なら入力を残す。通知は hook)
                  else save({ description: draft }, () => setDraft(null));
                }}
              >
                保存
              </Button>
            </div>
          </>
        )}
      </div>
      <div className="shrink-0 min-[840px]:w-80">
        <dl className="m-0 rounded-card border border-line bg-surface">
          <Row term="ステータス">
            {canEdit ? (
              <Menu
                trigger={
                  <CellButton
                    aria-label={`ステータス: ${projectStatusLabels[project.status]}`}
                    disabled={update.isPending}
                  >
                    {statusView}
                  </CellButton>
                }
                items={(Object.keys(projectStatusLabels) as Project["status"][]).map((status) => ({
                  key: status,
                  label: projectStatusLabels[status],
                  icon: <ProjectStatusIcon status={status} />,
                  checked: status === project.status,
                  onSelect: () => {
                    if (status !== project.status) save({ status });
                  },
                }))}
              />
            ) : (
              statusView
            )}
          </Row>
          <Row term="期間">
            {canEdit ? (
              <>
                <DateField
                  label="開始日"
                  value={project.startDate}
                  disabled={update.isPending}
                  onChange={(v) => save({ startDate: v ?? undefined })}
                />
                <span className="inline-flex items-center gap-2">
                  –
                  <DateField
                    label="終了日"
                    value={project.endDate}
                    disabled={update.isPending}
                    onChange={(v) => save({ endDate: v ?? undefined })}
                  />
                </span>
              </>
            ) : (
              (periodText(project.startDate, project.endDate) ?? "—")
            )}
          </Row>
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
    </div>
  );
}
