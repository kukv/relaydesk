import { ChevronDown, X } from "lucide-react";
import { useId, useState, type ReactNode } from "react";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { Chip } from "../../ui/Chip";
import { Dialog } from "../../ui/Dialog";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Menu } from "../../ui/Menu";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import { useSession } from "../session/useSession";
import { dateTimeText } from "../tasks/dates";
import { useMembers, type Member, type WorkspaceRole } from "../workspace/useMembers";
import {
  splitInvitations,
  useInvitations,
  useInvite,
  useRemoveMember,
  useResendInvitation,
  useRevokeInvitation,
  useUpdateMemberRole,
  type Invitation,
} from "./useSettings";

export const roleLabels: Record<WorkspaceRole, string> = { admin: "管理者", member: "メンバー", viewer: "閲覧者" };

// 割り当てられるロール。Viewer の割り当ては画面に出さない(親 §7)
const assignableRoles: WorkspaceRole[] = ["admin", "member"];

/** メンバー: 人の一覧(ロールの変更・外す)と招待(admin だけ)。 */
export function MembersSection({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  return (
    <>
      <MemberList workspaceId={workspaceId} canEdit={canEdit} />
      {canEdit && <Invitations workspaceId={workspaceId} />}
    </>
  );
}

function MemberList({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useMembers(workspaceId);
  const meId = useSession().data?.id;
  const updateRole = useUpdateMemberRole(workspaceId);
  // 確認のダイアログの送信は別の mutation にする(mutate ごとの onSuccess が他の行の変更に食われないように)
  const updateMyRole = useUpdateMemberRole(workspaceId);
  const remove = useRemoveMember(workspaceId);
  const [removing, setRemoving] = useState<Member | null>(null);
  // 自分のロールを変えると管理の操作をすぐ失い、自分では戻せないので確かめる
  const [myNextRole, setMyNextRole] = useState<WorkspaceRole | null>(null);
  // エージェントはエージェントの画面(3 段目)で扱う
  const people = query.data?.filter((m) => m.principal.kind === "user");
  return (
    <SettingsSection title="メンバー" description="ワークスペースの人と、そのロール">
      {people === undefined ? (
        query.isError ? (
          <ErrorState
            message="メンバーを読み込めませんでした"
            onRetry={() => void query.refetch()}
            retrying={query.isFetching}
          />
        ) : (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        )
      ) : (
        <RowList label="メンバーの一覧">
          {people.map((m) => {
            const isMe = m.principal.id === meId;
            // サービスアカウントは管理者が状態を追えるよう一覧に出すが、ロールの変更と外す操作は出さない
            const manageable = canEdit && !m.serviceAccount;
            return (
              <RowItem key={m.principal.id}>
                <Avatar kind="user" name={m.displayName} />
                <span className="min-w-0 flex-1 truncate">
                  {m.displayName}
                  {isMe && <span className="ml-1.5 text-xs text-ink-sub">(あなた)</span>}
                </span>
                {m.serviceAccount && <Chip>サービスアカウント</Chip>}
                {manageable ? (
                  <Menu
                    trigger={
                      <Button variant="ghost" size="sm" aria-label={`${m.displayName} のロール: ${roleLabels[m.role]}`}>
                        {roleLabels[m.role]}
                        <ChevronDown aria-hidden="true" className="size-3.5" strokeWidth={2} />
                      </Button>
                    }
                    items={assignableRoles.map((role) => ({
                      label: roleLabels[role],
                      checked: m.role === role,
                      onSelect: () => {
                        if (m.role === role) return;
                        if (isMe) setMyNextRole(role);
                        else updateRole.mutate({ principalId: m.principal.id, role });
                      },
                    }))}
                  />
                ) : (
                  <span className="text-xs text-ink-sub">{roleLabels[m.role]}</span>
                )}
                {manageable && !isMe && (
                  <IconButton
                    size="sm"
                    label={`${m.displayName} を外す`}
                    onClick={() => setRemoving(m)}
                    icon={<X aria-hidden="true" className="size-3.5" strokeWidth={2} />}
                  />
                )}
              </RowItem>
            );
          })}
        </RowList>
      )}
      <Dialog
        open={removing !== null}
        onOpenChange={(open) => !open && setRemoving(null)}
        title="メンバーを外しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setRemoving(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() =>
                removing && remove.mutate(removing.principal.id, { onSuccess: () => setRemoving(null) })
              }
            >
              外す
            </Button>
          </>
        }
      >
        <p className="m-0">
          {removing?.displayName} をワークスペースから外します。チームからも外れ、このワークスペースを見られなくなります
        </p>
      </Dialog>
      <Dialog
        open={myNextRole !== null}
        onOpenChange={(open) => !open && setMyNextRole(null)}
        title="自分のロールを変えますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setMyNextRole(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={updateMyRole.isPending}
              onClick={() =>
                myNextRole !== null &&
                meId !== undefined &&
                updateMyRole.mutate({ principalId: meId, role: myNextRole }, { onSuccess: () => setMyNextRole(null) })
              }
            >
              {myNextRole === null ? "変える" : `${roleLabels[myNextRole]}にする`}
            </Button>
          </>
        }
      >
        <p className="m-0">
          自分のロールを{myNextRole === null ? "" : roleLabels[myNextRole]}に変えると、メンバーの管理や設定の変更がすぐにできなくなります。元に戻すには他の管理者に頼む必要があります
        </p>
      </Dialog>
    </SettingsSection>
  );
}

function Invitations({ workspaceId }: { workspaceId: string }) {
  const query = useInvitations(workspaceId, true);
  const invite = useInvite(workspaceId);
  const resend = useResendInvitation(workspaceId);
  const revoke = useRevokeInvitation(workspaceId);
  const formId = useId();
  const [email, setEmail] = useState("");
  const [revoking, setRevoking] = useState<Invitation | null>(null);
  const ready = email.trim() !== "";
  const { pending, expired } = splitInvitations(query.data ?? []);

  return (
    <SettingsSection title="招待" description="メールアドレス宛てに招待します。招待は 24 時間で期限が切れます">
      <form
        id={formId}
        className="flex items-end gap-2"
        onSubmit={(e) => {
          e.preventDefault();
          if (!ready || invite.isPending) return;
          invite.mutate(email.trim(), { onSuccess: () => setEmail("") });
        }}
      >
        <div className="min-w-0 flex-1">
          <TextField
            label="メールアドレス"
            type="email"
            autoComplete="off"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
          />
        </div>
        <Button variant="primary" type="submit" disabled={!ready} loading={invite.isPending}>
          招待する
        </Button>
      </form>
      {query.data === undefined ? (
        query.isError ? (
          <ErrorState
            message="招待を読み込めませんでした"
            onRetry={() => void query.refetch()}
            retrying={query.isFetching}
          />
        ) : (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        )
      ) : (
        <>
          <InvitationList
            title="未処理の招待"
            empty="未処理の招待はありません"
            invitations={pending}
            action={(i) => (
              <>
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`${i.email} に再送`}
                  disabled={resend.isPending}
                  onClick={() => resend.mutate(i.id)}
                >
                  再送
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`${i.email} の招待を取り消す`}
                  onClick={() => setRevoking(i)}
                >
                  取り消す
                </Button>
              </>
            )}
          />
          {expired.length > 0 && (
            <InvitationList
              title="期限切れの招待"
              empty=""
              invitations={expired}
              action={(i) => (
                <Button
                  variant="ghost"
                  size="sm"
                  aria-label={`${i.email} に再送`}
                  disabled={resend.isPending}
                  onClick={() => resend.mutate(i.id)}
                >
                  再送
                </Button>
              )}
            />
          )}
        </>
      )}
      <Dialog
        open={revoking !== null}
        onOpenChange={(open) => !open && setRevoking(null)}
        title="招待を取り消しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setRevoking(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={revoke.isPending}
              onClick={() => revoking && revoke.mutate(revoking.id, { onSuccess: () => setRevoking(null) })}
            >
              取り消す
            </Button>
          </>
        }
      >
        <p className="m-0">{revoking?.email} への招待を取り消します。届いたメールからは参加できなくなります</p>
      </Dialog>
    </SettingsSection>
  );
}

function InvitationList({
  title,
  empty,
  invitations,
  action,
}: {
  title: string;
  empty: string;
  invitations: Invitation[];
  action: (i: Invitation) => ReactNode;
}) {
  return (
    <div className="flex flex-col gap-2">
      <h3 className="m-0 text-sm font-semibold">{title}</h3>
      {invitations.length === 0 ? (
        <p className="m-0 text-xs text-ink-sub">{empty}</p>
      ) : (
        <RowList label={title}>
          {invitations.map((i) => (
            <RowItem key={i.id}>
              <span className="min-w-0 flex-1 truncate">{i.email}</span>
              <span className="text-xs text-ink-sub">期限 {dateTimeText(i.expiresAt)}</span>
              {action(i)}
            </RowItem>
          ))}
        </RowList>
      )}
    </div>
  );
}
