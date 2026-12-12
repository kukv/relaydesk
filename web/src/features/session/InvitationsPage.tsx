import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Mail } from "lucide-react";
import { useState, type MouseEvent } from "react";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Button } from "../../ui/Button";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";
import { dateTimeText } from "../tasks/dates";
import { CreateWorkspaceDialog } from "../workspace/CreateWorkspaceDialog";
import type { Me } from "./useSession";

type MyInvitation = components["schemas"]["MyInvitation"];

function failedMessage(error: unknown): string {
  if (error instanceof ApiError && error.status === 409) {
    return "招待の期限が切れているか、すでに参加しています。管理者に招待の再送を頼んでください";
  }
  if (error instanceof ApiError && error.status === 404) {
    return "この招待はもう使えません。管理者に招待し直してもらってください";
  }
  return "招待を処理できませんでした。時間をおいてもう一度お試しください";
}

/** 自分宛ての招待。所属が無いときの行き先で、システム管理者はここでワークスペースを作れる。 */
export function InvitationsPage({
  me,
  onOpenWorkspace,
  onOpenAdmin,
  onSignOut,
}: {
  me: Me;
  onOpenWorkspace: (workspaceId: string) => void;
  onOpenAdmin: () => void;
  onSignOut: () => void;
}) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const [creating, setCreating] = useState(false);
  const invitations = useQuery({
    queryKey: ["my-invitations"],
    queryFn: async () => {
      const { data } = await api.GET("/api/me/invitations");
      if (data === undefined) {
        throw new Error("empty invitations response");
      }
      return data;
    },
  });
  const respond = useMutation({
    mutationFn: async ({ invitation, accept }: { invitation: MyInvitation; accept: boolean }) => {
      const params = { params: { path: { invitationId: invitation.id } } };
      if (accept) {
        await api.POST("/api/me/invitations/{invitationId}/accept", params);
        // 行き先の画面が古い一覧で「所属していない」と判断しないよう、取り直し終えてから移る。
        // 一覧を見ている画面が無くても(招待の画面など)キャッシュにあれば取り直す
        await queryClient.invalidateQueries({ queryKey: ["workspaces"], refetchType: "all" });
      } else {
        await api.POST("/api/me/invitations/{invitationId}/decline", params);
      }
      return { invitation, accept };
    },
    onSuccess: ({ invitation, accept }) => {
      void queryClient.invalidateQueries({ queryKey: ["my-invitations"] });
      if (accept) onOpenWorkspace(invitation.workspaceId);
    },
    onError: (error) => {
      void queryClient.invalidateQueries({ queryKey: ["my-invitations"] });
      showNotice(failedMessage(error));
    },
  });

  const openAdmin = (e: MouseEvent<HTMLAnchorElement>) => {
    // 修飾キー付きのクリックはブラウザに任せ、新しいタブなどで開ける
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    onOpenAdmin();
  };

  return (
    <main className="min-h-svh bg-ground p-4 text-ink">
      <div className="mx-auto flex max-w-lg flex-col gap-4 pt-10">
        <div className="flex items-center gap-3">
          <h1 className="m-0 flex-1 text-lg font-semibold">招待</h1>
          {/* スマホではタップ対象を 44px にする */}
          <Button variant="ghost" size="sm" className="min-h-11 min-[840px]:min-h-0" onClick={onSignOut}>
            サインアウト
          </Button>
        </div>
        {me.systemAdmin && (
          <div className="flex items-center gap-3">
            <Button variant="primary" onClick={() => setCreating(true)}>
              ワークスペースを作る
            </Button>
            <a href="/admin" onClick={openAdmin} className="text-ui text-accent-hover underline">
              システム管理
            </a>
          </div>
        )}
        {invitations.isPending ? (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        ) : invitations.isError ? (
          <ErrorState
            message="招待を読み込めませんでした"
            onRetry={() => void invitations.refetch()}
            retrying={invitations.isFetching}
          />
        ) : invitations.data.length === 0 ? (
          <EmptyState
            icon={<Mail aria-hidden="true" className="size-7" strokeWidth={1.6} />}
            title="届いている招待はありません"
            description="ワークスペースの管理者に招待してもらうと、ここに届きます"
          />
        ) : (
          <ul className="m-0 flex list-none flex-col gap-2 p-0">
            {invitations.data.map((invitation) => (
              <li
                key={invitation.id}
                className="flex items-center gap-3 rounded-card border border-line bg-surface px-3.5 py-3"
              >
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate font-semibold">{invitation.workspaceName}</span>
                  <span className="text-xs text-ink-sub">
                    期限 {dateTimeText(invitation.expiresAt)}
                  </span>
                </div>
                <Button
                  variant="secondary"
                  size="sm"
                  disabled={respond.isPending}
                  onClick={() => respond.mutate({ invitation, accept: false })}
                >
                  辞退する
                </Button>
                <Button
                  variant="primary"
                  size="sm"
                  disabled={respond.isPending}
                  onClick={() => respond.mutate({ invitation, accept: true })}
                >
                  参加する
                </Button>
              </li>
            ))}
          </ul>
        )}
      </div>
      {me.systemAdmin && (
        <CreateWorkspaceDialog
          open={creating}
          onOpenChange={setCreating}
          onCreated={(workspace) => onOpenWorkspace(workspace.id)}
        />
      )}
    </main>
  );
}
