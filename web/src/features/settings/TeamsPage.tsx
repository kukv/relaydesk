import { Ellipsis, Plus, ShieldCheck, Users, X } from "lucide-react";
import { useId, useState } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { cx } from "../../ui/cx";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { Picker } from "../../ui/Picker";
import { Popover } from "../../ui/Popover";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import { useSession } from "../session/useSession";
import { useTeams } from "../tasks/useTasks";
import type { Team } from "../tasks/view";
import { useMembers, useMyRole, type Member } from "../workspace/useMembers";
import {
  useAddTeamMember,
  useCreateTeam,
  useDeleteTeam,
  useRemoveTeamMember,
  useRenameTeam,
  useSetTeamRole,
} from "./useSettings";

/**
 * チーム(サイドメニューと設定の両方から来る)。作成・名前の変更・削除とチームの管理者の指名はワークスペースの admin、
 * メンバーの出し入れは admin と、そのチームの管理者だけ(権限の表)。
 * embedded は設定の枠の中に出すとき(余白は枠が持ち、見出しは節の h2)。
 */
export function TeamsPage({ workspaceId, embedded = false }: { workspaceId: string; embedded?: boolean }) {
  const teams = useTeams(workspaceId);
  const members = useMembers(workspaceId);
  const isAdmin = useMyRole(workspaceId) === "admin";
  const meId = useSession().data?.id;
  const [creating, setCreating] = useState(false);
  const [renaming, setRenaming] = useState<Team | null>(null);
  const [deleting, setDeleting] = useState<Team | null>(null);
  const remove = useDeleteTeam(workspaceId);

  const failed = [teams, members].filter((q) => q.isError && q.data === undefined);
  let content;
  if (failed.length > 0) {
    content = (
      <ErrorState
        message="チームを読み込めませんでした"
        onRetry={() => failed.forEach((q) => void q.refetch())}
        retrying={failed.some((q) => q.isFetching)}
      />
    );
  } else if (teams.data === undefined || members.data === undefined) {
    content = (
      <div className="flex justify-center p-6 text-ink-sub">
        <Spinner />
      </div>
    );
  } else if (teams.data.length === 0) {
    content = (
      <EmptyState
        icon={<Users aria-hidden="true" className="size-7" strokeWidth={1.6} />}
        title="チームはまだありません"
        description={isAdmin ? "チームを作ると、担当者やメンションにまとめて指定できます" : "チームは管理者が作れます"}
      />
    );
  } else {
    // サービスアカウントはチームに入れない
    const people = members.data.filter((m) => m.principal.kind === "user" && !m.serviceAccount);
    content = teams.data.map((team) => (
      <TeamCard
        key={team.id}
        workspaceId={workspaceId}
        team={team}
        people={people}
        isAdmin={isAdmin}
        // チームの管理者は自分のチームのメンバーだけ出し入れできる
        canManageMembers={isAdmin || team.members.some((m) => m.userId === meId && m.role === "admin")}
        onRename={() => setRenaming(team)}
        onDelete={() => setDeleting(team)}
      />
    ));
  }

  return (
    <div className={cx("flex flex-col gap-6", !embedded && "max-w-3xl p-4 min-[840px]:p-6")}>
      <div className="flex flex-wrap items-center justify-between gap-3">
        {/* 設定の枠の中(embedded)では見出し「ワークスペース設定」の下の節なので h2 にする */}
        {embedded ? (
          <h2 className="m-0 text-base font-semibold">チーム</h2>
        ) : (
          <h1 className="m-0 text-lg font-semibold">チーム</h1>
        )}
        {isAdmin && (
          <Button variant="primary" onClick={() => setCreating(true)}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            チームを作る
          </Button>
        )}
      </div>
      {content}
      {creating && <CreateTeamDialog workspaceId={workspaceId} onClose={() => setCreating(false)} />}
      {renaming !== null && (
        <RenameTeamDialog workspaceId={workspaceId} team={renaming} onClose={() => setRenaming(null)} />
      )}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="チームを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSuccess: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          {deleting?.name} を削除します。担当者やメンションに指定していたところからは外れます
        </p>
      </Dialog>
    </div>
  );
}

function TeamCard({
  workspaceId,
  team,
  people,
  isAdmin,
  canManageMembers,
  onRename,
  onDelete,
}: {
  workspaceId: string;
  team: Team;
  people: Member[];
  isAdmin: boolean;
  canManageMembers: boolean;
  onRename: () => void;
  onDelete: () => void;
}) {
  const add = useAddTeamMember(workspaceId);
  const remove = useRemoveTeamMember(workspaceId);
  const setRole = useSetTeamRole(workspaceId);
  const [adding, setAdding] = useState(false);
  const candidates = people.filter((p) => !team.members.some((m) => m.userId === p.principal.id));
  const addLabel = `${team.name} にメンバーを追加`;
  return (
    <SettingsSection
      title={team.name}
      action={
        <div className="flex items-center gap-1">
          {canManageMembers && (
            <Popover
              label={addLabel}
              open={adding}
              onOpenChange={setAdding}
              trigger={
                <Button variant="secondary" size="sm" aria-label={addLabel} disabled={candidates.length === 0}>
                  <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
                  メンバーを追加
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
                onChange={([userId]) => {
                  setAdding(false);
                  if (userId !== undefined) add.mutate({ teamId: team.id, userId });
                }}
                placeholder="メンバーを探す"
              />
            </Popover>
          )}
          {isAdmin && (
            <Menu
              trigger={
                <IconButton
                  size="sm"
                  label={`${team.name} のメニュー`}
                  icon={<Ellipsis aria-hidden="true" className="size-4" strokeWidth={2} />}
                />
              }
              items={[
                { label: "名前を変える", onSelect: onRename },
                { label: "削除", danger: true, onSelect: onDelete },
              ]}
            />
          )}
        </div>
      }
    >
      {team.members.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">メンバーはまだいません</p>
      ) : (
        <RowList label={`${team.name} のメンバー`}>
          {team.members.map((m) => (
            <RowItem key={m.userId}>
              <Avatar kind="user" name={m.displayName} />
              <span className="min-w-0 flex-1 truncate">{m.displayName}</span>
              {m.role === "admin" && <Chip>チームの管理者</Chip>}
              {isAdmin && (
                <Menu
                  trigger={
                    <IconButton
                      size="sm"
                      label={`${m.displayName} のチームでの役割`}
                      disabled={setRole.isPending}
                      icon={<ShieldCheck aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                    />
                  }
                  items={[
                    m.role === "admin"
                      ? {
                          label: "チームの管理者から外す",
                          onSelect: () => setRole.mutate({ teamId: team.id, userId: m.userId, role: "member" }),
                        }
                      : {
                          label: "チームの管理者にする",
                          onSelect: () => setRole.mutate({ teamId: team.id, userId: m.userId, role: "admin" }),
                        },
                  ]}
                />
              )}
              {canManageMembers && (
                <IconButton
                  size="sm"
                  label={`${m.displayName} を${team.name}から外す`}
                  disabled={remove.isPending}
                  onClick={() => remove.mutate({ teamId: team.id, userId: m.userId })}
                  icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                />
              )}
            </RowItem>
          ))}
        </RowList>
      )}
    </SettingsSection>
  );
}

// 名前を 1 つ入れるダイアログ(作成と名前の変更)
function NameDialog({
  title,
  submitLabel,
  initial,
  pending,
  onSubmit,
  onClose,
}: {
  title: string;
  submitLabel: string;
  initial: string;
  pending: boolean;
  onSubmit: (name: string) => void;
  onClose: () => void;
}) {
  const formId = useId();
  const [name, setName] = useState(initial);
  const ready = name.trim() !== "" && name.trim() !== initial;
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
          <Button variant="primary" type="submit" form={formId} disabled={!ready} loading={pending}>
            {submitLabel}
          </Button>
        </>
      }
    >
      <form
        id={formId}
        onSubmit={(e) => {
          e.preventDefault();
          if (ready && !pending) onSubmit(name.trim());
        }}
      >
        <TextField label="名前" value={name} onChange={(e) => setName(e.target.value)} required />
      </form>
    </Dialog>
  );
}

function CreateTeamDialog({ workspaceId, onClose }: { workspaceId: string; onClose: () => void }) {
  const create = useCreateTeam(workspaceId);
  return (
    <NameDialog
      title="チームを作る"
      submitLabel="作る"
      initial=""
      pending={create.isPending}
      onSubmit={(name) => create.mutate(name, { onSuccess: onClose })}
      onClose={onClose}
    />
  );
}

function RenameTeamDialog({ workspaceId, team, onClose }: { workspaceId: string; team: Team; onClose: () => void }) {
  const rename = useRenameTeam(workspaceId);
  return (
    <NameDialog
      title="チームの名前を変える"
      submitLabel="保存"
      initial={team.name}
      pending={rename.isPending}
      onSubmit={(name) => rename.mutate({ teamId: team.id, name }, { onSuccess: onClose })}
      onClose={onClose}
    />
  );
}
