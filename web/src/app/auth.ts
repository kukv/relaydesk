import { ErrorResponse, ErrorTimeout, UserManager, WebStorageStateStore } from "oidc-client-ts";
import type { PublicConfig } from "../config";

export type Auth = {
  signIn(): Promise<void>;
  handleCallback(): Promise<void>;
  getToken(): Promise<string | null>;
  // 利用者のサインアウト。IdP のセッションも終える(end_session へ移り、戻らない)
  signOut(): Promise<void>;
  // ローカルのサインイン情報だけを消す(サーバがトークンを拒否したとき)
  removeUser(): Promise<void>;
};

type TokenSource = Pick<UserManager, "getUser" | "signinSilent" | "removeUser">;

// 期限のこの秒数前から更新する。期限ぎりぎりのトークンで送って途中で切れるのを避ける。
export const REFRESH_MARGIN_SECONDS = 60;

// 一時障害で更新に失敗し、今のトークンがまだ有効なとき、次に更新を試みるまで空ける時間。
// 空けないと、期限までの間は API を呼ぶたびに IdP へ更新を送り直してしまう。
export const RETRY_INTERVAL_MS = 10_000;

// IdP の一時障害を表すエラーコード(RFC 6749 / 6750)。拒否ではないので refresh token を消さない。
const TRANSIENT_ERRORS = new Set(["server_error", "temporarily_unavailable"]);

// oidc-client-ts が OAuth のエラー本文の無い HTTP エラーに付けるメッセージ(`${statusText} (${status})`)の
// うち、時間をおけば直りうるもの(429・5xx)。
const TRANSIENT_HTTP_STATUS = /\((?:429|5\d\d)\)/;

// 更新の失敗が一時的なもの(時間をおけば直りうる)か。一時的でなければ、何度試しても同じ失敗になる。
// - 通信障害(fetch の TypeError)・タイムアウト・IdP の一時障害コード・429 / 5xx
// - ゲートウェイの HTML のエラーページ(Content-Type が JSON でない)
// それ以外(拒否の ErrorResponse・応答の検証失敗など)は恒久的とみなす。
function isTransient(error: unknown): boolean {
  if (error instanceof ErrorResponse) {
    return TRANSIENT_ERRORS.has(error.error ?? "");
  }
  if (error instanceof TypeError || error instanceof ErrorTimeout) {
    return true;
  }
  if (!(error instanceof Error)) {
    return false;
  }
  return (
    TRANSIENT_HTTP_STATUS.test(error.message) ||
    error.message.startsWith("Invalid response Content-Type")
  );
}

// 期限切れ(または期限間近)でもリフレッシュトークンがあれば 1 回だけ更新を試みる(翌朝の再訪で再サインインを求めないため)。
// 同時に呼ばれた場合は進行中の更新を共有し、signinSilent を重複させない。
// - 恒久的な失敗(IdP の拒否・結果なし・応答の検証失敗など)なら、ユーザ情報を消して null(呼び出し側は 401 → ウェルカム画面)。
//   何度試しても同じ失敗になるので、ユーザ情報を残すと再試行から抜け出せない。
// - 一時的な失敗(通信障害・タイムアウト・IdP の一時障害)はユーザ情報を残す。今のトークンがまだ失効していなければ
//   それを返し(期限前 60 秒の更新に失敗しても呼び出しは通す)、失効していれば例外を投げる(その呼び出しだけが失敗し、再試行できる)。
//   今のトークンを返したときは、RETRY_INTERVAL_MS の間は更新を試みずに今のトークンを返す。
export function createTokenGetter(manager: TokenSource): () => Promise<string | null> {
  let refreshing: Promise<string | null> | null = null;
  // この時刻(ms)までは、失効していないトークンの更新を試みない。
  let retryAt = 0;

  // 拒否されても、別タブが先に同じ refresh token で更新していれば(ローテーションで旧トークンは無効)、
  // localStorage には新しいユーザが入っている。それを使い、消さない(消すと全タブがサインアウトされる)。
  const rejected = async (usedRefreshToken: string): Promise<string | null> => {
    const current = await manager.getUser();
    if (current !== null && current.refresh_token !== usedRefreshToken && !current.expired) {
      return current.access_token;
    }
    await manager.removeUser();
    return null;
  };

  // 更新に時間がかかって、その間に失効しているかもしれないので、この時点で読み直して確かめる。
  const stillValid = async (error: unknown): Promise<string> => {
    const current = await manager.getUser();
    if (current !== null && !current.expired) {
      retryAt = Date.now() + RETRY_INTERVAL_MS;
      return current.access_token;
    }
    throw error;
  };

  const refresh = (usedRefreshToken: string): Promise<string | null> => {
    refreshing ??= manager
      .signinSilent()
      .then(
        (renewed) =>
          renewed !== null && !renewed.expired
            ? renewed.access_token
            : rejected(usedRefreshToken),
        (error: unknown) => (isTransient(error) ? stillValid(error) : rejected(usedRefreshToken)),
      )
      .finally(() => {
        refreshing = null;
      });
    return refreshing;
  };

  return async () => {
    const user = await manager.getUser();
    if (user === null) {
      return null;
    }
    const expiring =
      user.expired || (user.expires_in !== undefined && user.expires_in <= REFRESH_MARGIN_SECONDS);
    if (!expiring) {
      return user.access_token;
    }
    if (!user.refresh_token) {
      return user.expired ? null : user.access_token;
    }
    if (!user.expired && Date.now() < retryAt) {
      return user.access_token;
    }
    return refresh(user.refresh_token);
  };
}

type SignOutSource = Pick<UserManager, "signoutRedirect" | "removeUser"> & {
  metadataService: Pick<UserManager["metadataService"], "getEndSessionEndpoint">;
};

// サインアウト。IdP が end_session を持てば、id_token_hint を付けてそこへ移り、IdP のセッションも終える
// (終えないと、次のサインインで IdP のセッションから同じ利用者に黙って戻る)。戻り先は post_logout_redirect_uri。
// signoutRedirect はローカルの利用者(localStorage)を先に消してから移るので、他のタブもサインアウト扱いになる。
// 移るときは画面が離れるまで解決しない(呼び出し側の /welcome への遷移とキャッシュの破棄は走らない)。
// end_session が無ければローカルの利用者を消すだけで解決する。IdP の設定を読めなければ例外(何も消さない)。
export function createSignOut(manager: SignOutSource): () => Promise<void> {
  return async () => {
    const endSession = await manager.metadataService.getEndSessionEndpoint();
    if (endSession === undefined) {
      await manager.removeUser();
      return;
    }
    await manager.signoutRedirect();
  };
}

export function createAuth(cfg: PublicConfig): Auth {
  const manager = new UserManager({
    authority: cfg.issuer,
    client_id: cfg.clientId,
    redirect_uri: cfg.redirectUri,
    post_logout_redirect_uri: cfg.postLogoutRedirectUri,
    scope: cfg.scope,
    response_type: "code",
    // 更新は getToken だけが行う(自動更新と同時に走ると refresh token を二重に使うため)。
    automaticSilentRenew: false,
    userStore: new WebStorageStateStore({ store: window.localStorage }),
  });

  return {
    signIn: () => manager.signinRedirect(),
    async handleCallback() {
      // リダイレクトとサイレント更新(iframe)の両方のコールバックを処理する。
      await manager.signinCallback();
    },
    getToken: createTokenGetter(manager),
    signOut: createSignOut(manager),
    removeUser: () => manager.removeUser(),
  };
}
