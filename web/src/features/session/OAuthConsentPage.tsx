import { useMutation, useQuery } from "@tanstack/react-query";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";
import { Button } from "../../ui/Button";
import { ErrorState } from "../../ui/ErrorState";
import { Spinner } from "../../ui/Spinner";

const expiredMessage = "この承認の依頼は期限切れか、すでに処理されました";

// 戻り先の見せ方。client_name は登録した人が自由に書けるので、サーバが戻り先から決めたこちらを主に出す
const destinationLabels: Record<components["schemas"]["OAuthRequest"]["destination"], string> = {
  claude: "Claude(Anthropic のクラウド)",
  local: "この PC で動いているアプリ",
};

/**
 * Claude のアプリやローカルのアプリ(Claude Code・Codex など)が relaydesk の MCP へつなぐときの承認画面。
 * 許可・拒否の結果の戻り先(claude.ai か loopback の URL)は onRedirect で SPA の外へ移る。
 */
export function OAuthConsentPage({
  requestId,
  onRedirect,
}: {
  requestId: string | undefined;
  onRedirect: (url: string) => void;
}) {
  const { api } = useApp();
  const request = useQuery({
    queryKey: ["oauth-request", requestId],
    enabled: requestId !== undefined,
    // 処理済み・期限切れの 404 は繰り返さず、すぐ案内する。ほかの失敗は「再試行」で取り直せる
    retry: false,
    queryFn: async () => {
      const { data } = await api.GET("/api/oauth/requests/{requestId}", {
        params: { path: { requestId: requestId ?? "" } },
      });
      if (data === undefined) {
        throw new Error("empty oauth request response");
      }
      return data;
    },
  });
  const answer = useMutation({
    mutationFn: async (approve: boolean) => {
      const params = { params: { path: { requestId: requestId ?? "" } } };
      const { data } = approve
        ? await api.POST("/api/oauth/requests/{requestId}/approve", params)
        : await api.POST("/api/oauth/requests/{requestId}/deny", params);
      if (data === undefined) {
        throw new Error("empty oauth redirect response");
      }
      return data;
    },
    onSuccess: ({ redirectTo }) => onRedirect(redirectTo),
    onError: (error) => {
      if (!isNotFound(error)) {
        showNotice("処理できませんでした。時間をおいてもう一度お試しください");
      }
    },
  });

  const expired = requestId === undefined || isNotFound(request.error) || isNotFound(answer.error);
  // 移動が始まるまでの間に押し直さないよう、成功した後も押せないままにする
  const busy = answer.isPending || answer.isSuccess;
  const answering = (approve: boolean) => answer.isPending && answer.variables === approve;

  return (
    <main className="flex min-h-svh items-center justify-center bg-ground p-4 text-ink">
      <div className="flex w-full max-w-md flex-col gap-4 rounded-card border border-line bg-surface p-5">
        <h1 className="m-0 text-lg font-semibold">アプリの接続を承認する</h1>
        {expired ? (
          <p role="alert" className="m-0 text-ui text-ink-sub">
            {expiredMessage}
          </p>
        ) : request.isPending ? (
          <div className="flex justify-center p-6 text-ink-sub">
            <Spinner />
          </div>
        ) : request.isError ? (
          <ErrorState
            message="承認の依頼を読み込めませんでした"
            onRetry={() => void request.refetch()}
            retrying={request.isFetching}
          />
        ) : (
          <>
            <dl className="m-0 flex flex-col gap-0.5">
              <dt className="text-xs text-ink-sub">戻り先</dt>
              <dd className="m-0 text-base font-semibold">{destinationLabels[request.data.destination]}</dd>
              <dd className="m-0 text-xs text-ink-sub">{request.data.redirectHost}</dd>
            </dl>
            <p className="m-0 text-ui">許可すると、このアプリがあなたとして relaydesk のタスクを読み書きできるようになります</p>
            <div className="flex flex-col gap-0.5 text-xs text-ink-sub">
              {/* 名前は登録した人が自由に書ける(空白の無い長い名前もある)。anywhere は最小幅にも効くので、カードごと横にはみ出さない */}
              <p className="m-0 wrap-anywhere">アプリが名乗っている名前: {request.data.clientName}</p>
              <p className="m-0">名前はアプリが自由に名乗れます。戻り先に心当たりが無ければ拒否してください</p>
            </div>
            <div className="flex justify-end gap-2">
              <Button variant="secondary" loading={answering(false)} disabled={busy} onClick={() => answer.mutate(false)}>
                拒否する
              </Button>
              <Button variant="primary" loading={answering(true)} disabled={busy} onClick={() => answer.mutate(true)}>
                許可する
              </Button>
            </div>
          </>
        )}
      </div>
    </main>
  );
}

function isNotFound(error: unknown): boolean {
  return error instanceof ApiError && error.status === 404;
}
