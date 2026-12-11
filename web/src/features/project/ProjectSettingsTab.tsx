import { Lock, Plus, X } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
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
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { COLOR_CHOICES, ColorChoices } from "../settings/ColorChoices";
import { useProjectProperties, useTeams } from "../tasks/useTasks";
import type { Property, Team } from "../tasks/view";
import { useMembers, type Member } from "../workspace/useMembers";
import { participantChoices, participantName, type Participant } from "./participants";
import { projectStatusLabels } from "./ProjectLayout";
import {
  projectPatch,
  useAddParticipant,
  useCreateProjectProperty,
  useProject,
  usePutPropertySelection,
  useRemoveParticipant,
  useTransferOwner,
  useUpdateProject,
  type ProjectPatchBody,
} from "./useProject";
import type { Project } from "./useProjects";

type Props = { workspaceId: string; projectId: string };

/** プロパティの型の表示名(親 §8 の 8 つ)。 */
export const propertyTypeLabels: Record<Property["type"], string> = {
  text: "テキスト",
  number: "数値",
  date: "日付",
  single_select: "単一選択",
  multi_select: "複数選択",
  person: "人",
  url: "URL",
  checkbox: "チェックボックス",
};

// 見本 A-settings の節: 見出し・説明・右上の操作、下に中身
function SettingsSection({
  title,
  description,
  action,
  children,
}: {
  title: string;
  description?: string;
  action?: ReactNode;
  children: ReactNode;
}) {
  const headingId = useId();
  return (
    <section aria-labelledby={headingId} className="flex flex-col gap-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="flex flex-col gap-1">
          <h2 id={headingId} className="m-0 text-base font-semibold">
            {title}
          </h2>
          {description !== undefined && <p className="m-0 text-xs text-ink-sub">{description}</p>}
        </div>
        {action}
      </div>
      {children}
    </section>
  );
}

// 枠つきの行の一覧(見本 A-settings の表の行の形)
function RowList({ label, children }: { label: string; children: ReactNode }) {
  return (
    <ul aria-label={label} className="m-0 flex list-none flex-col rounded-card border border-line bg-surface p-0">
      {children}
    </ul>
  );
}

function RowItem({ children }: { children: ReactNode }) {
  return (
    <li className="flex min-h-10 items-center gap-2.5 border-b border-line-soft px-3 py-1.5 last:border-b-0">
      {children}
    </li>
  );
}

/** プロジェクトの「設定」タブ(オーナーだけ): 基本情報・参加者(非公開のとき)・オーナー・プロパティ。 */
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
      <OwnerSection workspaceId={workspaceId} project={project} members={members} teams={teams} />
      <PropertiesSection workspaceId={workspaceId} projectId={projectId} />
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

// 非公開のプロジェクトの参加者(人・チーム)。オーナーは外せない(先にオーナーを移す)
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

  return (
    <SettingsSection
      title="参加者"
      description="非公開のプロジェクトを見られるのは参加者だけです。チームを足すと、そのチームのメンバー全員が参加者になります"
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
            placeholder="人・チームを探す"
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

// オーナーの移譲。移す先はワークスペースの人(Viewer を除く)。移すと自分は設定を変えられなくなるので確かめる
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
    (m) => m.principal.kind === "user" && m.role !== "viewer" && m.principal.id !== project.ownerId,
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
  const [creating, setCreating] = useState(false);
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
  const own = properties.data.filter((p) => p.property.projectOnly && !p.property.archived);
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
      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 className="m-0 text-sm font-semibold">このプロジェクト専用のプロパティ</h3>
          <Button variant="secondary" size="sm" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            専用のプロパティを追加
          </Button>
        </div>
        {own.length === 0 ? (
          <p className="m-0 text-xs text-ink-sub">専用のプロパティはまだありません</p>
        ) : (
          <RowList label="このプロジェクト専用のプロパティ">
            {own.map(({ property }) => (
              <RowItem key={property.id}>
                <span className="min-w-0 flex-1 truncate">{property.name}</span>
                <span className="text-xs text-ink-sub">{propertyTypeLabels[property.type]}</span>
              </RowItem>
            ))}
          </RowList>
        )}
      </div>
      {creating && (
        <CreatePropertyDialog workspaceId={workspaceId} projectId={projectId} onClose={() => setCreating(false)} />
      )}
    </SettingsSection>
  );
}

const typeOptions = (Object.keys(propertyTypeLabels) as Property["type"][]).map((value) => ({
  value,
  label: propertyTypeLabels[value],
}));

type OptionDraft = { key: number; name: string; color: string };

// 専用のプロパティを作る。単一選択・複数選択は選択肢(名前と色)を付けられる。名前の無い選択肢は送らない
function CreatePropertyDialog({ workspaceId, projectId, onClose }: Props & { onClose: () => void }) {
  const create = useCreateProjectProperty(workspaceId, projectId);
  const formId = useId();
  const [name, setName] = useState("");
  const [type, setType] = useState<Property["type"]>("text");
  const [options, setOptions] = useState<OptionDraft[]>([]);
  const [nextKey, setNextKey] = useState(0);
  const isSelect = type === "single_select" || type === "multi_select";
  const ready = name.trim() !== "";

  const setOption = (key: number, change: Partial<OptionDraft>) =>
    setOptions((list) => list.map((o) => (o.key === key ? { ...o, ...change } : o)));
  const addOption = () => {
    setOptions((list) => [
      ...list,
      { key: nextKey, name: "", color: COLOR_CHOICES[list.length % COLOR_CHOICES.length].value },
    ]);
    setNextKey((k) => k + 1);
  };
  const submit = () => {
    const filled = options.filter((o) => o.name.trim() !== "").map((o) => ({ name: o.name.trim(), color: o.color }));
    create.mutate(
      { name: name.trim(), type, ...(isSelect && filled.length > 0 ? { options: filled } : {}) },
      { onSuccess: onClose },
    );
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title="専用のプロパティを追加"
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={create.isPending}>
            追加する
          </Button>
        </>
      }
    >
      <form
        id={formId}
        className="flex flex-col gap-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !create.isPending) submit();
        }}
      >
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
        <Select label="型" value={type} onValueChange={(v) => setType(v as Property["type"])} options={typeOptions} />
        {isSelect && (
          <div className="flex flex-col gap-2">
            <span className="text-xs font-medium text-ink">選択肢</span>
            {options.map((o, i) => (
              <div key={o.key} className="flex flex-col gap-1.5 rounded-control border border-line-soft p-2">
                <div className="flex items-center gap-2">
                  <div className="min-w-0 flex-1">
                    <TextField
                      label={`選択肢 ${i + 1} の名前`}
                      hideLabel
                      placeholder={`選択肢 ${i + 1}`}
                      value={o.name}
                      onChange={(e) => setOption(o.key, { name: e.target.value })}
                    />
                  </div>
                  <IconButton
                    size="sm"
                    label={`選択肢 ${i + 1} を外す`}
                    onClick={() => setOptions((list) => list.filter((x) => x.key !== o.key))}
                    icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                  />
                </div>
                <ColorChoices
                  label={`選択肢 ${i + 1} の色`}
                  value={o.color}
                  onChange={(color) => setOption(o.key, { color })}
                />
              </div>
            ))}
            <div>
              <Button variant="ghost" size="sm" onClick={addOption}>
                <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
                選択肢を追加
              </Button>
            </div>
          </div>
        )}
      </form>
    </Dialog>
  );
}
