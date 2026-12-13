import type { QueryClient } from "@tanstack/react-query";
import { createApi } from "../api/client";
import type { Auth } from "./auth";
import { showNotice } from "./notice";
import type { createAppRouter } from "./router";
import { createWorkspaceEvents } from "./workspaceEvents";

/** サーバへの接続(api と SSE)を組む。401 はウェルカム画面へ、無効にされた利用者(403 account_disabled)は案内の画面へ戻す。 */
export function createServices(
  auth: Auth,
  queryClient: QueryClient,
  router: ReturnType<typeof createAppRouter>,
) {
  const onUnauthorized = () => {
    // サーバが拒否したトークンを localStorage に残さない
    auth.removeUser().catch(() => showNotice("サインイン情報を消せませんでした"));
    queryClient.removeQueries({ queryKey: ["session"] });
    void router.navigate({ to: "/welcome", replace: true });
  };
  // 無効にされた利用者は、どの画面でも案内の画面へ。サインイン情報は残す(サインアウトは案内の画面から)
  const onAccountDisabled = () => void router.navigate({ to: "/disabled", replace: true });
  const api = createApi(auth.getToken, onUnauthorized, onAccountDisabled);
  const events = createWorkspaceEvents(auth.getToken, onUnauthorized);
  return { api, events };
}
