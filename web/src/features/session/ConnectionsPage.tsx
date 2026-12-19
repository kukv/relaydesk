import { useMutation, useQueryClient } from "@tanstack/react-query";
import { Copy, Plug, Trash2 } from "lucide-react";
import { useState } from "react";
import { ApiError } from "../../api/client";
import { useApp } from "../../app/AppProviders";
import { copyText } from "../../app/clipboard";
import { showNotice } from "../../app/notice";
import { spaClick } from "../../app/spaLink";
import { Button } from "../../ui/Button";
import { Dialog } from "../../ui/Dialog";
import { EmptyState } from "../../ui/EmptyState";
import { ErrorState } from "../../ui/ErrorState";
import { IconButton } from "../../ui/IconButton";
import { Spinner } from "../../ui/Spinner";
import { dateTimeText } from "../tasks/dates";
import { useOAuthConnections, type OAuthConnection } from "./useOAuthConnections";

/** 自分の MCP に接続中のアプリ(Claude(Web・Desktop・スマホ)や Claude Code・Codex など)。切断すると、そのアプリは使えなくなる。 */
export function ConnectionsPage({ onBack }: { onBack: () => void }) {
  const { api, mcpUrl } = useApp();
  const queryClient = useQueryClient();
  const connections = useOAuthConnections();
  const [disconnecting, setDisconnecting] = useState<OAuthConnection | null>(null);
  const disconnect = useMutation({
    mutationFn: (connectionId: string) =>
      api.DELETE("/api/me/oauth-connections/{connectionId}", { params: { path: { connectionId } } }),
    onSuccess: () => {
      setDisconnecting(null);
      void queryClient.invalidateQueries({ queryKey: ["oauth-connections"] });
    },
    onError: () => showNotice("切断できませんでした。時間をおいてもう一度お試しください"),
  });
  const disabled = connections.error instanceof ApiError && connections.error.status === 404;

  return (
    <main className="min-h-svh bg-ground p-4 text-ink">
      <div className="mx-auto flex max-w-lg flex-col gap-4 pt-10">
        <a href="/" onClick={(e) => spaClick(e, onBack)} className="self-start text-ui text-accent-hover underline">
          ワークスペースへ戻る
        </a>
        <h1 className="m-0 text-lg font-semibold">接続中のアプリ</h1>
        {/* スマホの Claude で登録するときに URL を探さずに済むよう、接続が無いときも出す。サーバが無効と答えたら出さない */}
        {mcpUrl !== undefined && !disabled && (
          <section
            aria-labelledby="mcp-url-heading"
            className="flex flex-col gap-1.5 rounded-card border border-line bg-surface px-3.5 py-3"
          >
            <h2 id="mcp-url-heading" className="m-0 text-ui font-semibold">
              Claude に登録する URL
            </h2>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 text-ui break-all">{mcpUrl}</code>
              <IconButton
                size="sm"
                label="URL をコピー"
                className="max-[839px]:size-11"
                onClick={() => void copyText(mcpUrl)}
                icon={<Copy aria-hidden="true" className="size-3.5" strokeWidth={2} />}
              />
            </div>
            <p className="m-0 text-xs text-ink-sub">Claude の設定のコネクタにこの URL を足すと、relaydesk につなげます</p>
          </section>
        )}
        {connections.isPending ? (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        ) : disabled ? (
          <EmptyState
            icon={<Plug aria-hidden="true" className="size-7" strokeWidth={1.6} />}
            title="この relaydesk では MCP は有効になっていません"
            description="管理者が MCP_URL を設定すると、Claude(Web・Desktop・スマホ)や Claude Code・Codex から接続できるようになります"
          />
        ) : connections.isError ? (
          <ErrorState
            message="接続中のアプリを読み込めませんでした"
            onRetry={() => void connections.refetch()}
            retrying={connections.isFetching}
          />
        ) : connections.data.length === 0 ? (
          <EmptyState
            icon={<Plug aria-hidden="true" className="size-7" strokeWidth={1.6} />}
            title="接続中のアプリはありません"
            description="Claude(Web・Desktop・スマホ)や Claude Code・Codex から relaydesk の MCP に接続して承認すると、ここに並びます"
          />
        ) : (
          <ul className="m-0 flex list-none flex-col gap-2 p-0">
            {connections.data.map((connection) => (
              <li
                key={connection.id}
                className="flex items-center gap-3 rounded-card border border-line bg-surface px-3.5 py-3"
              >
                <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                  <span className="truncate font-semibold">{connection.clientName}</span>
                  <span className="text-xs text-ink-sub">接続 {dateTimeText(connection.connectedAt)}</span>
                  <span className="text-xs text-ink-sub">
                    最後に使った日時{" "}
                    {connection.lastUsedAt === undefined ? "まだ使われていません" : dateTimeText(connection.lastUsedAt)}
                  </span>
                </div>
                <IconButton
                  size="sm"
                  label={`${connection.clientName} を切断`}
                  onClick={() => setDisconnecting(connection)}
                  icon={<Trash2 aria-hidden="true" className="size-3.5" strokeWidth={1.8} />}
                />
              </li>
            ))}
          </ul>
        )}
      </div>
      <Dialog
        open={disconnecting !== null}
        onOpenChange={(open) => !open && setDisconnecting(null)}
        title="アプリを切断しますか"
        footer={
          <>
            <Button variant="secondary" onClick={() => setDisconnecting(null)}>
              キャンセル
            </Button>
            <Button
              variant="danger"
              loading={disconnect.isPending}
              onClick={() => disconnecting && disconnect.mutate(disconnecting.id)}
            >
              切断する
            </Button>
          </>
        }
      >
        <p className="m-0">
          「{disconnecting?.clientName}」を切断します。このアプリは relaydesk を読み書きできなくなり、使うには承認し直す必要があります。
        </p>
      </Dialog>
    </main>
  );
}
