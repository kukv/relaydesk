import { Lock, Pencil, Plus, X } from "lucide-react";
import { useId, useState } from "react";
import { Avatar } from "../../ui/Avatar";
import { Chip } from "../../ui/Chip";
import { Button } from "../../ui/Button";
import { Checkbox } from "../../ui/Checkbox";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { SegmentedControl } from "../../ui/SegmentedControl";
import { Select } from "../../ui/Select";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { PropertiesSection as PropertyDefinitions, propertyTypeLabels } from "../settings/PropertiesSection";
import { useProjectProperties, useTeams } from "../tasks/useTasks";
import type { Team } from "../tasks/view";
import { useMembers, useMyRole, type Member } from "../workspace/useMembers";
import { AutofixSection } from "./AutofixSection";
import { participantChoices, participantName, type Participant } from "./participants";
import { projectStatusLabels } from "./ProjectLayout";
import {
  projectPatch,
  useAddParticipant,
  useArchiveProject,
  useProject,
  usePutPropertySelection,
  useRemoveParticipant,
  useTransferOwner,
  useUnarchiveProject,
  useUpdateProject,
  type ProjectPatchBody,
} from "./useProject";
import type { Project } from "./useProjects";
import {
  useCreateWorkRepository,
  useDeleteWorkRepository,
  useGithubRepositories,
  useUpdateWorkRepository,
  useWorkRepositories,
  type WorkRepository,
} from "./useWorkRepositories";

type Props = { workspaceId: string; projectId: string };

/**
 * プロジェクトの「設定」タブ(オーナーだけ): 基本情報・参加者(非公開のとき)・作業するリポジトリ・自動修正・オーナー・
 * プロパティ。
 */
export function ProjectSettingsTab({ workspaceId, projectId }: Props) {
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
        message="設定を読み込めませんでした"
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
  // URL を直に開いた・オーナーを移した直後も、オーナーでなければ設定を出さない
  if (project.myRole !== "owner") {
    return (
      <EmptyState
        icon={<Lock aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="プロジェクトの設定を変えられるのはオーナーだけです"
        description="変えたいことがあれば、オーナーに頼んでください"
      />
    );
  }
  return (
    <div className="flex max-w-3xl flex-col gap-8">
      <GeneralSection workspaceId={workspaceId} project={project} />
      {project.visibility === "private" && (
        <ParticipantsSection workspaceId={workspaceId} project={project} members={members} teams={teams} />
      )}
      <RepositoriesSection workspaceId={workspaceId} projectId={projectId} />
      <AutofixSection workspaceId={workspaceId} projectId={projectId} />
      <OwnerSection workspaceId={workspaceId} project={project} members={members} teams={teams} />
      <PropertiesSection workspaceId={workspaceId} projectId={projectId} />
      <ArchiveSection workspaceId={workspaceId} project={project} />
    </div>
  );
}

type Draft = Partial<Record<"name" | "description" | "startDate" | "endDate", string>> &
  Partial<Pick<ProjectPatchBody, "status" | "visibility">>;

const statusOptions = (Object.keys(projectStatusLabels) as Project["status"][]).map((value) => ({
  value,
  label: projectStatusLabels[value],
}));

const visibilities = [
  { value: "public", label: "公開" },
  { value: "private", label: "非公開" },
];

// 名前・説明・期間・ステータス・公開範囲。触った項目だけを手元に持ち(取り直しで消さない)、保存で今の値に重ねて全部送る
function GeneralSection({ workspaceId, project }: { workspaceId: string; project: Project }) {
  const update = useUpdateProject(workspaceId, project.id);
  const formId = useId();
  const [draft, setDraft] = useState<Draft>({});
  const set = (change: Draft) => setDraft((d) => ({ ...d, ...change }));
  const value = {
    name: draft.name ?? project.name,
    description: draft.description ?? project.description,
    startDate: draft.startDate ?? project.startDate ?? "",
    endDate: draft.endDate ?? project.endDate ?? "",
    status: draft.status ?? project.status,
    visibility: draft.visibility ?? project.visibility,
  };
  const dirty = Object.keys(draft).length > 0;
  const ready = dirty && value.name.trim() !== "";

  const save = () => {
    const change: Partial<ProjectPatchBody> = { ...draft, name: value.name.trim() };
    // 空にした日付は省く(= 期間なし)
    if (draft.startDate !== undefined) change.startDate = draft.startDate === "" ? undefined : draft.startDate;
    if (draft.endDate !== undefined) change.endDate = draft.endDate === "" ? undefined : draft.endDate;
    update.mutate(projectPatch(project, change), { onSuccess: () => setDraft({}) });
  };

  return (
    <SettingsSection title="基本情報">
      <form
        id={formId}
        className="flex flex-col gap-3 rounded-card border border-line bg-surface p-4"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !update.isPending) save();
        }}
      >
        <TextField label="名前" value={value.name} onChange={(e) => set({ name: e.target.value })} required />
        <TextArea
          label="説明"
          rows={3}
          value={value.description}
          onChange={(e) => set({ description: e.target.value })}
        />
        <div className="grid grid-cols-2 gap-3">
          <TextField
            label="開始日"
            type="date"
            value={value.startDate}
            onChange={(e) => set({ startDate: e.target.value })}
          />
          <TextField
            label="終了日"
            type="date"
            value={value.endDate}
            onChange={(e) => set({ endDate: e.target.value })}
          />
        </div>
        <Select
          label="ステータス"
          value={value.status}
          onValueChange={(v) => set({ status: v as Project["status"] })}
          options={statusOptions}
        />
        <div className="flex flex-col gap-1">
          <span className="text-xs font-medium text-ink">公開範囲</span>
          <SegmentedControl
            label="公開範囲"
            items={visibilities}
            value={value.visibility}
            onChange={(v) => set({ visibility: v as Project["visibility"] })}
          />
          <p className="m-0 text-xs text-ink-sub">
            {value.visibility === "public"
              ? "ワークスペースのメンバー全員が見られます"
              : "参加者(人・チーム)だけが見られます"}
          </p>
        </div>
        <div className="flex justify-end gap-2">
          {dirty && (
            <Button variant="secondary" onClick={() => setDraft({})}>
              元に戻す
            </Button>
          )}
          <Button variant="primary" type="submit" disabled={!ready} loading={update.isPending}>
            変更を保存
          </Button>
        </div>
      </form>
    </SettingsSection>
  );
}

function ParticipantAvatarName({ participant, name }: { participant: Participant; name: string }) {
  return (
    <>
      <Avatar kind={participant.kind} name={name} />
      <span className="min-w-0 flex-1 truncate">{name}</span>
    </>
  );
}

// 非公開のプロジェクトの参加者(人・エージェント・チーム)。オーナーは外せない(先にオーナーを移す)。サービスアカウントは
// 自動修正の設定だけで入る・外れるので、「サービスアカウント」の印を出して外す操作を出さない
function ParticipantsSection({
  workspaceId,
  project,
  members,
  teams,
}: {
  workspaceId: string;
  project: Project;
  members: Member[];
  teams: Team[];
}) {
  const add = useAddParticipant(workspaceId, project.id);
  const remove = useRemoveParticipant(workspaceId, project.id);
  const [adding, setAdding] = useState(false);
  const name = (p: Participant) => participantName(p, members, teams);
  const choices = participantChoices(project.participants, members, teams);
  const isOwner = (p: Participant) => p.kind === "user" && p.id === project.ownerId;
  const isServiceAccount = (p: Participant) =>
    members.some((m) => m.principal.kind === p.kind && m.principal.id === p.id && m.serviceAccount);

  return (
    <SettingsSection
      title="参加者"
      description="非公開のプロジェクトを見られるのは参加者だけです。エージェントも参加者にできます。チームを足すと、そのチームのメンバー全員が参加者になります"
      action={
        <Popover
          label="参加者を追加"
          open={adding}
          onOpenChange={setAdding}
          trigger={
            <Button variant="secondary" disabled={choices.length === 0}>
              <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
              参加者を追加
            </Button>
          }
        >
          <Picker
            items={choices}
            getKey={(p) => `${p.kind}:${p.id}`}
            getLabel={name}
            renderItem={(p) => <ParticipantAvatarName participant={p} name={name(p)} />}
            selected={[]}
            onChange={([key]) => {
              const p = choices.find((c) => `${c.kind}:${c.id}` === key);
              if (p === undefined) return;
              setAdding(false);
              add.mutate(p);
            }}
            placeholder="人・エージェント・チームを探す"
          />
        </Popover>
      }
    >
      <RowList label="参加者の一覧">
        {project.participants.map((p) => (
          <RowItem key={`${p.kind}:${p.id}`}>
            <ParticipantAvatarName participant={p} name={name(p)} />
            {isOwner(p) ? (
              <Chip>オーナー</Chip>
            ) : isServiceAccount(p) ? (
              <Chip>サービスアカウント</Chip>
            ) : (
              <IconButton
                size="sm"
                label={`${name(p)} を外す`}
                disabled={remove.isPending}
                onClick={() => remove.mutate(p)}
                icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            )}
          </RowItem>
        ))}
      </RowList>
    </SettingsSection>
  );
}

const touch = "max-[839px]:size-11";

// エージェントが作業するリポジトリ。候補は GitHub App が入っているもの(開いたときに取る)。登録・編集は説明とイメージを入れるダイアログ
function RepositoriesSection({ workspaceId, projectId }: Props) {
  const repositories = useWorkRepositories(workspaceId, projectId);
  const create = useCreateWorkRepository(workspaceId, projectId);
  const update = useUpdateWorkRepository(workspaceId, projectId);
  const remove = useDeleteWorkRepository(workspaceId, projectId);
  const [picking, setPicking] = useState(false);
  const candidates = useGithubRepositories(workspaceId, picking);
  // イメージを変えられるのはワークスペースの管理者だけ(サーバも 403 で拒む)
  const canEditImage = useMyRole(workspaceId) === "admin";
  const [adding, setAdding] = useState<string | null>(null);
  const [editing, setEditing] = useState<WorkRepository | null>(null);
  const registered = repositories.data ?? [];
  const choices = (candidates.data ?? []).filter(
    (c) => !registered.some((r) => r.fullName.toLowerCase() === c.fullName.toLowerCase()),
  );

  return (
    <SettingsSection
      title="作業するリポジトリ"
      description="エージェントが作業するリポジトリです。GitHub App が入っているリポジトリから選びます"
      action={
        <Popover
          label="リポジトリを追加"
          open={picking}
          onOpenChange={setPicking}
          trigger={
            <Button variant="secondary">
              <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
              リポジトリを追加
            </Button>
          }
        >
          {candidates.isError ? (
            <p className="m-0 px-2 py-1.5 text-xs text-ink-sub">候補を読み込めませんでした</p>
          ) : candidates.data === undefined ? (
            <div className="flex justify-center p-3 text-ink-sub">
              <Spinner />
            </div>
          ) : (
            <Picker
              items={choices}
              getKey={(c) => c.fullName}
              getLabel={(c) => c.fullName}
              selected={[]}
              onChange={([fullName]) => {
                if (fullName === undefined) return;
                setPicking(false);
                setAdding(fullName);
              }}
              placeholder="リポジトリを探す"
              emptyText={
                candidates.data.length === 0 ? "GitHub App が入っているリポジトリがありません" : undefined
              }
            />
          )}
        </Popover>
      }
    >
      {repositories.isError && repositories.data === undefined ? (
        <ErrorState
          message="作業するリポジトリを読み込めませんでした"
          onRetry={() => void repositories.refetch()}
          retrying={repositories.isFetching}
        />
      ) : repositories.data === undefined ? (
        <div className="flex justify-center p-6 text-ink-sub">
          <Spinner />
        </div>
      ) : registered.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">まだ登録されていません</p>
      ) : (
        <RowList label="作業するリポジトリの一覧">
          {registered.map((r) => (
            <RowItem key={r.id}>
              <span className="flex min-w-0 flex-1 flex-col">
                <span className="truncate font-medium">{r.fullName}</span>
                <span className="truncate text-xs text-ink-sub">{r.description}</span>
                <span className="truncate text-xs text-ink-sub">{r.sandboxImage === "" ? "既定" : r.sandboxImage}</span>
              </span>
              <IconButton
                size="sm"
                className={touch}
                label={`${r.fullName} を編集`}
                onClick={() => setEditing(r)}
                icon={<Pencil aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
              />
              <IconButton
                size="sm"
                className={touch}
                label={`${r.fullName} を外す`}
                disabled={remove.isPending}
                onClick={() => remove.mutate(r.id)}
                icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            </RowItem>
          ))}
        </RowList>
      )}
      {adding !== null && (
        <RepositoryDialog
          title="リポジトリを登録"
          submitLabel="登録する"
          fullName={adding}
          canEditImage={canEditImage}
          saving={create.isPending}
          onClose={() => setAdding(null)}
          onSubmit={(v) => create.mutate({ fullName: adding, ...v }, { onSuccess: () => setAdding(null) })}
        />
      )}
      {editing !== null && (
        <RepositoryDialog
          title="リポジトリを編集"
          submitLabel="保存"
          fullName={editing.fullName}
          repository={editing}
          canEditImage={canEditImage}
          saving={update.isPending}
          onClose={() => setEditing(null)}
          onSubmit={(v) => update.mutate({ id: editing.id, body: v }, { onSuccess: () => setEditing(null) })}
        />
      )}
    </SettingsSection>
  );
}

// 登録と編集の入力(説明とイメージ)。イメージは空なら既定。管理者でなければイメージは読み取りだけで、送らない
function RepositoryDialog({
  title,
  submitLabel,
  fullName,
  repository,
  canEditImage,
  saving,
  onClose,
  onSubmit,
}: {
  title: string;
  submitLabel: string;
  fullName: string;
  repository?: WorkRepository;
  canEditImage: boolean;
  saving: boolean;
  onClose: () => void;
  onSubmit: (values: { description: string; sandboxImage?: string }) => void;
}) {
  const formId = useId();
  const [description, setDescription] = useState(repository?.description ?? "");
  const [sandboxImage, setSandboxImage] = useState(repository?.sandboxImage ?? "");
  const ready = description.trim() !== "";
  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={title}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={saving}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !saving) {
            onSubmit(
              canEditImage
                ? { description: description.trim(), sandboxImage: sandboxImage.trim() }
                : { description: description.trim() },
            );
          }
        }}
      >
        <p className="m-0 font-medium">{fullName}</p>
        <TextField
          label="説明"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
          maxLength={200}
          required
        />
        <TextField
          label="イメージ"
          value={sandboxImage}
          onChange={(e) => setSandboxImage(e.target.value)}
          placeholder="空なら既定"
          readOnly={!canEditImage}
          hint={canEditImage ? undefined : "イメージを変えられるのはワークスペースの管理者だけです"}
        />
      </form>
    </Dialog>
  );
}

// オーナーの移譲。移す先はワークスペースの人(Viewer とサービスアカウントを除く)。移すと自分は設定を変えられなくなるので確かめる
function OwnerSection({
  workspaceId,
  project,
  members,
  teams,
}: {
  workspaceId: string;
  project: Project;
  members: Member[];
  teams: Team[];
}) {
  const transfer = useTransferOwner(workspaceId, project.id);
  const [picking, setPicking] = useState(false);
  const [target, setTarget] = useState<Member | null>(null);
  const candidates = members.filter(
    (m) => m.principal.kind === "user" && m.role !== "viewer" && !m.serviceAccount && m.principal.id !== project.ownerId,
  );
  const owner: Participant = { kind: "user", id: project.ownerId };
  return (
    <SettingsSection
      title="オーナー"
      description="オーナーはプロジェクトの設定を変えられます。移すと、あなたは参加者として残ります"
      action={
        <Popover
          label="オーナーを移す"
          open={picking}
          onOpenChange={setPicking}
          trigger={
            <Button variant="secondary" disabled={candidates.length === 0}>
              オーナーを移す
            </Button>
          }
        >
          <Picker
            items={candidates}
            getKey={(m) => m.principal.id}
            getLabel={(m) => m.displayName}
            renderItem={(m) => (
              <>
                <Avatar kind="user" name={m.displayName} />
                <span className="min-w-0 flex-1 truncate">{m.displayName}</span>
              </>
            )}
            selected={[]}
            onChange={([id]) => {
              setPicking(false);
              setTarget(candidates.find((m) => m.principal.id === id) ?? null);
            }}
            placeholder="メンバーを探す"
          />
        </Popover>
      }
    >
      <RowList label="オーナー">
        <RowItem>
          <ParticipantAvatarName participant={owner} name={participantName(owner, members, teams)} />
        </RowItem>
      </RowList>
      <Dialog
        open={target !== null}
        onOpenChange={(open) => !open && setTarget(null)}
        title="オーナーを移しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setTarget(null)}>
              キャンセル
            </Button>
            <Button
              variant="primary"
              loading={transfer.isPending}
              onClick={() =>
                target && transfer.mutate(target.principal.id, { onSuccess: () => setTarget(null) })
              }
            >
              移す
            </Button>
          </>
        }
      >
        <p className="m-0">
          {target?.displayName} をオーナーにします。移した後は、このプロジェクトの設定を変えられなくなります
        </p>
      </Dialog>
    </SettingsSection>
  );
}

// 使う共通のプロパティの選択と、プロジェクト専用のプロパティ
function PropertiesSection({ workspaceId, projectId }: Props) {
  const properties = useProjectProperties(workspaceId, projectId);
  const select = usePutPropertySelection(workspaceId, projectId);
  if (properties.isError && properties.data === undefined) {
    return (
      <SettingsSection title="プロパティ">
        <ErrorState
          message="プロパティを読み込めませんでした"
          onRetry={() => void properties.refetch()}
          retrying={properties.isFetching}
        />
      </SettingsSection>
    );
  }
  if (properties.data === undefined) {
    return (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  }
  const shared = properties.data.filter((p) => !p.property.projectOnly);
  const sharedShown = shared.filter((p) => !p.property.archived);
  // 選択は全体を送る。アーカイブした定義の選択も残す(画面には出さない)
  const selectedIds = shared.filter((p) => p.selected).map((p) => p.property.id);
  const toggle = (id: string, on: boolean) =>
    select.mutate(on ? [...selectedIds, id] : selectedIds.filter((x) => x !== id));

  return (
    <SettingsSection
      title="プロパティ"
      description="タスクに出すプロパティを選びます。選ぶのをやめても、タスクの値は残ります"
    >
      <div className="flex flex-col gap-2">
        <h3 className="m-0 text-sm font-semibold">ワークスペースのプロパティ</h3>
        {sharedShown.length === 0 ? (
          <p className="m-0 text-xs text-ink-sub">ワークスペースのプロパティはまだありません(管理者が設定で作れます)</p>
        ) : (
          <RowList label="ワークスペースのプロパティ">
            {sharedShown.map(({ property, selected }) => (
              <RowItem key={property.id}>
                <Checkbox
                  label={property.name}
                  checked={selected}
                  disabled={select.isPending}
                  onCheckedChange={(on) => toggle(property.id, on)}
                  className="min-w-0 flex-1"
                />
                <span className="text-xs text-ink-sub">{propertyTypeLabels[property.type]}</span>
              </RowItem>
            ))}
          </RowList>
        )}
      </div>
      <PropertyDefinitions workspaceId={workspaceId} projectId={projectId} canEdit />
    </SettingsSection>
  );
}

// アーカイブ(一覧・移動先・マイタスクから外す。中身は編集できる。いつでも解除できる)。アーカイブは確かめてから、解除は確かめずに行う
function ArchiveSection({ workspaceId, project }: { workspaceId: string; project: Project }) {
  const archive = useArchiveProject(workspaceId, project.id);
  const unarchive = useUnarchiveProject(workspaceId, project.id);
  const [confirming, setConfirming] = useState(false);
  return (
    <SettingsSection
      title="アーカイブ"
      description="アーカイブすると、サイドバーとプロジェクトの一覧から隠れ、マイタスクにも出なくなり、タスクの移動先からも外れます。解除すれば戻せます"
    >
      <div>
        {project.archived ? (
          <Button variant="secondary" loading={unarchive.isPending} onClick={() => unarchive.mutate()}>
            アーカイブを解除
          </Button>
        ) : (
          <Button variant="secondary" onClick={() => setConfirming(true)}>
            アーカイブする
          </Button>
        )}
      </div>
      <Dialog
        open={confirming}
        onOpenChange={setConfirming}
        title="プロジェクトをアーカイブしますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setConfirming(false)}>
              キャンセル
            </Button>
            <Button
              variant="primary"
              loading={archive.isPending}
              onClick={() => archive.mutate(undefined, { onSuccess: () => setConfirming(false) })}
            >
              アーカイブする
            </Button>
          </>
        }
      >
        <p className="m-0">
          {project.name} をサイドバーと一覧から隠し、マイタスクと移動先からも外します。設定からいつでも解除できます
        </p>
      </Dialog>
    </SettingsSection>
  );
}
