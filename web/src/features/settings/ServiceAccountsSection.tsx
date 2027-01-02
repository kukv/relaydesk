import { KeyRound, Pencil, Plus, Trash2 } from "lucide-react";
import { useId, useState, type FormEvent } from "react";
import { ApiError } from "../../api/client";
import { Avatar } from "../../ui/Avatar";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { RowItem, RowList, SettingsSection } from "../../ui/Settings";
import { Spinner } from "../../ui/Spinner";
import { TextArea } from "../../ui/TextArea";
import { TextField } from "../../ui/TextField";
import { useServiceAccounts, type ServiceAccount } from "../workspace/useServiceAccounts";
import { useCreateServiceAccount, useDeleteServiceAccount, useUpdateServiceAccount } from "./useSettings";

const touch = "max-[839px]:size-11";

type Editing = { kind: "new" } | { kind: "edit"; account: ServiceAccount };

/** サービスアカウント: 今いるものの一覧と、管理者の作成・編集・削除。 */
export function ServiceAccountsSection({ workspaceId, canEdit }: { workspaceId: string; canEdit: boolean }) {
  const query = useServiceAccounts(workspaceId);
  const remove = useDeleteServiceAccount(workspaceId);
  const [editing, setEditing] = useState<Editing | null>(null);
  const [deleting, setDeleting] = useState<ServiceAccount | null>(null);
  const accounts = query.data?.filter((a) => !a.deleted);

  return (
    <SettingsSection
      title="サービスアカウント"
      description="AI を使わない、システム用のアカウントです。ログインはできません"
      action={
        canEdit && (
          <Button variant="secondary" size="sm" onClick={() => setEditing({ kind: "new" })}>
            <Plus aria-hidden="true" className="size-3.5" strokeWidth={2} />
            サービスアカウントを作る
          </Button>
        )
      }
    >
      {accounts === undefined ? (
        query.isError ? (
          <ErrorState
            message="サービスアカウントを読み込めませんでした"
            onRetry={() => void query.refetch()}
            retrying={query.isFetching}
          />
        ) : (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        )
      ) : accounts.length === 0 ? (
        <EmptyState
          icon={<KeyRound aria-hidden="true" className="size-7" strokeWidth={1.6} />}
          title="サービスアカウントはまだありません"
        />
      ) : (
        <RowList label="サービスアカウントの一覧">
          {accounts.map((a) => (
            <RowItem key={a.id}>
              <Avatar kind="user" name={a.name} />
              <div className="flex min-w-0 flex-1 flex-col">
                <span className="truncate font-semibold">{a.name}</span>
                {a.description !== "" && <span className="truncate text-xs text-ink-sub">{a.description}</span>}
              </div>
              {canEdit && (
                <>
                  <IconButton
                    size="sm"
                    className={touch}
                    label={`${a.name}を編集`}
                    icon={<Pencil aria-hidden="true" className="size-4" strokeWidth={2} />}
                    onClick={() => setEditing({ kind: "edit", account: a })}
                  />
                  <IconButton
                    size="sm"
                    className={touch}
                    label={`${a.name}を削除`}
                    icon={<Trash2 aria-hidden="true" className="size-4" strokeWidth={2} />}
                    onClick={() => setDeleting(a)}
                  />
                </>
              )}
            </RowItem>
          ))}
        </RowList>
      )}
      {/* 閉じたら中身ごと消えるので、開くたびに入力とエラーが初期値に戻る */}
      {editing !== null && (
        <ServiceAccountDialog
          workspaceId={workspaceId}
          account={editing.kind === "edit" ? editing.account : undefined}
          onClose={() => setEditing(null)}
        />
      )}
      <Dialog
        open={deleting !== null}
        onOpenChange={(open) => !open && setDeleting(null)}
        title="サービスアカウントを削除しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDeleting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={remove.isPending}
              onClick={() => deleting && remove.mutate(deleting.id, { onSettled: () => setDeleting(null) })}
            >
              削除する
            </Button>
          </>
        }
      >
        <p className="m-0">
          {deleting?.name} を削除します。プロジェクトの参加者からも外れます。過去のタスクやコメントの名前は残ります。元には戻せません
        </p>
      </Dialog>
    </SettingsSection>
  );
}

function ServiceAccountDialog({
  workspaceId,
  account,
  onClose,
}: {
  workspaceId: string;
  account: ServiceAccount | undefined;
  onClose: () => void;
}) {
  const formId = useId();
  const create = useCreateServiceAccount(workspaceId);
  const update = useUpdateServiceAccount(workspaceId);
  const [name, setName] = useState(account?.name ?? "");
  const [description, setDescription] = useState(account?.description ?? "");
  const { error, isPending } = account === undefined ? create : update;
  // 同じ名前があるか、「自動化」(自動修正が使う名前)
  const nameTaken = error instanceof ApiError && error.status === 409;

  const submit = (e: FormEvent) => {
    e.preventDefault();
    const body = { name: name.trim(), description };
    if (account === undefined) {
      create.mutate(body, { onSuccess: onClose });
    } else {
      update.mutate({ serviceAccountId: account.id, body }, { onSuccess: onClose });
    }
  };

  return (
    <Dialog
      open
      onOpenChange={(open) => !open && onClose()}
      title={account === undefined ? "サービスアカウントを作る" : "サービスアカウントを編集"}
      footer={
        <>
          <Button variant="secondary" onClick={onClose}>
            キャンセル
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={isPending} disabled={name.trim() === ""}>
            {account === undefined ? "作る" : "保存"}
          </Button>
        </>
      }
    >
      <form id={formId} onSubmit={submit} className="flex flex-col gap-3">
        <TextField
          label="名前"
          error={nameTaken ? "この名前は使えません。同じ名前のサービスアカウントがあるか、予約された名前です" : undefined}
          value={name}
          onChange={(e) => setName(e.target.value)}
          autoComplete="off"
        />
        <TextArea
          label="説明"
          hint="何に使うアカウントか。500 文字まで"
          value={description}
          onChange={(e) => setDescription(e.target.value)}
        />
      </form>
    </Dialog>
  );
}
