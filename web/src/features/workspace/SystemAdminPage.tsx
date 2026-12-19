import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { ArrowLeft, Trash2 } from "lucide-react";
import { useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Spinner } from "../../ui/Spinner";
import { TextField } from "../../ui/TextField";
import { dateTimeText } from "../tasks/dates";
import { CreateWorkspaceDialog } from "./CreateWorkspaceDialog";

function isForbidden(error: unknown): boolean {
  return error instanceof ApiError && error.status === 403;
}

const FORBIDDEN_MESSAGE =
  "システム管理者ではなくなったため、この操作はできません。必要なら他のシステム管理者に頼んでください";

function addFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return "メールアドレスの形式を確かめてください";
  }
  if (error instanceof ApiError && error.status === 404) {
    return "このメールアドレスの利用者が見つかりません。確認済みのメールアドレスで一度サインインしてもらってから追加してください";
  }
  return "追加できませんでした。時間をおいてもう一度お試しください";
}

function removeFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) {
    return "最後のシステム管理者は外せません。先に別の人を追加してください";
  }
  return "外せませんでした。時間をおいてもう一度お試しください";
}

function disableFailedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 400) {
    return "自分自身は無効にできません。メールアドレスの形式も確かめてください";
  }
  if (error instanceof ApiError && error.status === 404) {
    return "このメールアドレスの利用者が見つかりません。確認済みのメールアドレスで一度サインインした人だけを無効にできます";
  }
  if (error instanceof ApiError && error.status === 409) {
    return "最後の有効なシステム管理者は無効にできません。先に別の人をシステム管理者に追加してください";
  }
  return "無効にできませんでした。時間をおいてもう一度お試しください";
}

/** システム管理者の一覧・追加・削除、利用者の無効化と、ワークスペースの作成(システム管理者だけが開ける)。 */
export function SystemAdminPage({
  meId,
  onBack,
  onOpenWorkspace,
}: {
  meId: string;
  onBack: () => void;
  onOpenWorkspace: (workspaceId: string) => void;
}) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const [email, setEmail] = useState("");
  const [creating, setCreating] = useState(false);
  const [disableEmail, setDisableEmail] = useState("");
  const [confirmingDisable, setConfirmingDisable] = useState(false);
  const admins = useQuery({
    queryKey: ["system-admins"],
    queryFn: async () => {
      const { data } = await api.GET("/api/system/admins");
      if (data === undefined) {
        throw new Error("empty admins response");
      }
      return data;
    },
  });
  const disabledUsers = useQuery({
    queryKey: ["system-disabled-users"],
    queryFn: async () => {
      const { data } = await api.GET("/api/system/disabled-users");
      if (data === undefined) {
        throw new Error("empty disabled users response");
      }
      return data;
    },
  });
  const invalidateAdmins = () => queryClient.invalidateQueries({ queryKey: ["system-admins"] });
  // 無効・有効にすると、管理者の一覧の「無効」の印も変わる
  const invalidateDisabled = () =>
    Promise.all([
      queryClient.invalidateQueries({ queryKey: ["system-disabled-users"] }),
      invalidateAdmins(),
    ]);
  // 権限が変わった(403・自分を外した)ので、セッション(systemAdmin)を取り直す。
  // システム管理者でなくなれば、経路の側がこの画面から / へ移す
  const refreshSession = () => queryClient.invalidateQueries({ queryKey: ["session"] });
  const forbidden = () => {
    showNotice(FORBIDDEN_MESSAGE);
    void refreshSession();
  };
  const add = useMutation({
    mutationFn: () => api.POST("/api/system/admins", { body: { email: email.trim() } }),
    onSuccess: () => {
      setEmail("");
      void invalidateAdmins();
    },
    onError: (error) => {
      if (isForbidden(error)) forbidden();
    },
  });
  const remove = useMutation({
    mutationFn: (userId: string) =>
      api.DELETE("/api/system/admins/{userId}", { params: { path: { userId } } }),
    onSuccess: (_, userId) => {
      void invalidateAdmins();
      if (userId === meId) void refreshSession();
    },
    onError: (error) => {
      if (isForbidden(error)) forbidden();
      else showNotice(removeFailedMessage(error));
    },
  });

  const disable = useMutation({
    mutationFn: () =>
      api.POST("/api/system/disabled-users", { body: { email: disableEmail.trim() } }),
    onSuccess: () => {
      setDisableEmail("");
      setConfirmingDisable(false);
      void invalidateDisabled();
    },
    onError: (error) => {
      if (isForbidden(error)) {
        setConfirmingDisable(false);
        forbidden();
      }
    },
  });
  // 開き直したときに前回のエラー表示を残さない
  const changeConfirming = (open: boolean) => {
    disable.reset();
    setConfirmingDisable(open);
  };
  const enable = useMutation({
    mutationFn: (userId: string) =>
      api.DELETE("/api/system/disabled-users/{userId}", { params: { path: { userId } } }),
    onSuccess: () => void invalidateDisabled(),
    onError: (error) => {
      if (isForbidden(error)) forbidden();
      else showNotice("有効に戻せませんでした。時間をおいてもう一度お試しください");
    },
  });

  return (
    <main className="min-h-svh bg-ground p-4 text-ink">
      <div className="mx-auto flex max-w-2xl flex-col gap-6 pt-6">
        <div className="flex items-center gap-2">
          <IconButton
            size="sm"
            label="戻る"
            icon={<ArrowLeft aria-hidden="true" className="size-4" strokeWidth={1.8} />}
            onClick={onBack}
          />
          <h1 className="m-0 text-lg font-semibold">システム管理</h1>
        </div>

        <section aria-labelledby="system-admins" className="flex flex-col gap-3">
          <h2 id="system-admins" className="m-0 text-base font-semibold">
            システム管理者
          </h2>
          {admins.isPending ? (
            <div className="flex justify-center p-6 text-ink-sub">
              <Spinner />
            </div>
          ) : admins.isError ? (
            <ErrorState
              message="システム管理者を読み込めませんでした"
              onRetry={() => void admins.refetch()}
              retrying={admins.isFetching}
            />
          ) : (
            <ul className="m-0 flex list-none flex-col rounded-card border border-line bg-surface p-0">
              {admins.data.map((admin) => (
                <li
                  key={admin.id}
                  className="flex items-center gap-3 border-b border-line-soft px-3.5 py-2.5 last:border-b-0"
                >
                  <div className="flex min-w-0 flex-1 flex-col">
                    <span className="flex items-center gap-2">
                      <span className="truncate">{admin.displayName}</span>
                      {admin.disabled && <Badge tone="neutral">無効</Badge>}
                    </span>
                    {admin.email !== undefined && (
                      <span className="truncate text-xs text-ink-sub">{admin.email}</span>
                    )}
                  </div>
                  <IconButton
                    size="sm"
                    label={`${admin.displayName} をシステム管理者から外す`}
                    icon={<Trash2 aria-hidden="true" className="size-4" strokeWidth={1.8} />}
                    disabled={remove.isPending}
                    onClick={() => remove.mutate(admin.id)}
                  />
                </li>
              ))}
            </ul>
          )}
          <form
            className="flex items-end gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (email.trim() !== "") add.mutate();
            }}
          >
            <div className="flex-1">
              <TextField
                label="追加するメールアドレス"
                type="email"
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                error={add.isError && !isForbidden(add.error) ? addFailedMessage(add.error) : undefined}
              />
            </div>
            <Button
              variant="secondary"
              type="submit"
              disabled={email.trim() === ""}
              loading={add.isPending}
            >
              追加
            </Button>
          </form>
        </section>

        <section aria-labelledby="system-disabled-users" className="flex flex-col gap-3">
          <h2 id="system-disabled-users" className="m-0 text-base font-semibold">
            無効の利用者
          </h2>
          <p className="m-0 text-ui text-ink-sub">
            無効にした利用者は relaydesk を使えません。ワークスペースの所属や担当は残ります
          </p>
          {disabledUsers.isPending ? (
            <div className="flex justify-center p-6 text-ink-sub">
              <Spinner />
            </div>
          ) : disabledUsers.isError ? (
            <ErrorState
              message="無効の利用者を読み込めませんでした"
              onRetry={() => void disabledUsers.refetch()}
              retrying={disabledUsers.isFetching}
            />
          ) : disabledUsers.data.length === 0 ? (
            <EmptyState title="無効の利用者はいません" />
          ) : (
            <ul className="m-0 flex list-none flex-col rounded-card border border-line bg-surface p-0">
              {disabledUsers.data.map((user) => (
                <li
                  key={user.id}
                  className="flex items-center gap-3 border-b border-line-soft px-3.5 py-2.5 last:border-b-0"
                >
                  <div className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate">{user.displayName}</span>
                    {user.email !== undefined && (
                      <span className="truncate text-xs text-ink-sub">{user.email}</span>
                    )}
                    <span className="text-xs text-ink-sub">{dateTimeText(user.disabledAt)} に無効</span>
                  </div>
                  <Button
                    variant="secondary"
                    size="sm"
                    aria-label={`${user.displayName} を有効に戻す`}
                    disabled={enable.isPending}
                    onClick={() => enable.mutate(user.id)}
                  >
                    有効に戻す
                  </Button>
                </li>
              ))}
            </ul>
          )}
          <form
            className="flex items-end gap-2"
            onSubmit={(e) => {
              e.preventDefault();
              if (disableEmail.trim() !== "") setConfirmingDisable(true);
            }}
          >
            <div className="flex-1">
              <TextField
                label="無効にするメールアドレス"
                type="email"
                value={disableEmail}
                onChange={(e) => setDisableEmail(e.target.value)}
              />
            </div>
            <Button variant="secondary" type="submit" disabled={disableEmail.trim() === ""}>
              無効にする
            </Button>
          </form>
        </section>

        <section aria-labelledby="system-workspaces" className="flex flex-col items-start gap-3">
          <h2 id="system-workspaces" className="m-0 text-base font-semibold">
            ワークスペース
          </h2>
          <p className="m-0 text-ui text-ink-sub">作った人がそのワークスペースの管理者になります</p>
          <Button variant="primary" onClick={() => setCreating(true)}>
            ワークスペースを作る
          </Button>
        </section>
      </div>
      <Dialog
        open={confirmingDisable}
        onOpenChange={changeConfirming}
        title="利用者を無効にしますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => changeConfirming(false)}>
              キャンセル
            </Button>
            <Button variant="danger" loading={disable.isPending} onClick={() => disable.mutate()}>
              無効にする
            </Button>
          </>
        }
      >
        <div className="flex flex-col gap-2">
          <p className="m-0">
            {disableEmail.trim()} を無効にします。この利用者は relaydesk を使えなくなります。あとで「有効に戻す」で戻せます。
          </p>
          {disable.isError && !isForbidden(disable.error) && (
            <p role="alert" className="m-0 text-xs text-danger-ink">
              {disableFailedMessage(disable.error)}
            </p>
          )}
        </div>
      </Dialog>
      <CreateWorkspaceDialog
        open={creating}
        onOpenChange={setCreating}
        onCreated={(workspace) => onOpenWorkspace(workspace.id)}
      />
    </main>
  );
}
