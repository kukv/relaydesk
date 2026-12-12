import {
  ErrorResponse,
  ErrorTimeout,
  InMemoryWebStorage,
  User,
  UserManager,
  WebStorageStateStore,
} from "oidc-client-ts";
import { afterEach, describe, expect, it, vi } from "vitest";
import { createSignOut, createTokenGetter, RETRY_INTERVAL_MS } from "./auth";

function user(fields: {
  access_token: string;
  expired: boolean;
  refresh_token?: string;
  expires_in?: number;
}): User {
  return fields as unknown as User;
}

function manager(current: User | null, signinSilent: () => Promise<User | null>) {
  return {
    getUser: vi.fn().mockResolvedValue(current),
    signinSilent: vi.fn(signinSilent),
    removeUser: vi.fn().mockResolvedValue(undefined),
  };
}

describe("createTokenGetter", () => {
  it("有効なトークンはそのまま返す", async () => {
    const m = manager(user({ access_token: "a", expired: false }), () => Promise.resolve(null));

    expect(await createTokenGetter(m)()).toBe("a");
    expect(m.signinSilent).not.toHaveBeenCalled();
  });

  it("未サインインなら null", async () => {
    const m = manager(null, () => Promise.resolve(null));

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.signinSilent).not.toHaveBeenCalled();
  });

  it("期限切れでリフレッシュトークンが無ければ更新を試みず null", async () => {
    const m = manager(user({ access_token: "old", expired: true }), () => Promise.resolve(null));

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.signinSilent).not.toHaveBeenCalled();
  });

  it("期限切れでも更新に成功すれば新しいトークンを返す", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.resolve(user({ access_token: "new", expired: false })),
    );

    expect(await createTokenGetter(m)()).toBe("new");
    expect(m.signinSilent).toHaveBeenCalledTimes(1);
  });

  it("拒否されたらユーザ情報を消して null", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new ErrorResponse({ error: "invalid_grant" })),
    );

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.removeUser).toHaveBeenCalledTimes(1);
  });

  it("更新結果が null ならユーザ情報を消して null", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.resolve(null),
    );

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.removeUser).toHaveBeenCalledTimes(1);
  });

  it("通信障害では例外を投げ、ユーザ情報を消さない", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new TypeError("Failed to fetch")),
    );

    await expect(createTokenGetter(m)()).rejects.toThrow("Failed to fetch");
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("タイムアウトでも例外を投げ、ユーザ情報を消さない", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new ErrorTimeout("Network timed out")),
    );

    await expect(createTokenGetter(m)()).rejects.toThrow("Network timed out");
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("別タブが先に更新していたら、拒否されてもその新しいトークンを使い、ユーザ情報を消さない", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r1" }), () =>
      Promise.reject(new ErrorResponse({ error: "invalid_grant" })),
    );
    m.getUser
      .mockResolvedValueOnce(user({ access_token: "old", expired: true, refresh_token: "r1" }))
      .mockResolvedValue(user({ access_token: "byOtherTab", expired: false, refresh_token: "r2" }));

    expect(await createTokenGetter(m)()).toBe("byOtherTab");
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("IdP の一時障害(server_error)では例外を投げ、ユーザ情報を消さない", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new ErrorResponse({ error: "server_error" })),
    );

    await expect(createTokenGetter(m)()).rejects.toBeInstanceOf(ErrorResponse);
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("IdP の一時障害(temporarily_unavailable)でも例外を投げる", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new ErrorResponse({ error: "temporarily_unavailable" })),
    );

    await expect(createTokenGetter(m)()).rejects.toBeInstanceOf(ErrorResponse);
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("期限の 60 秒前に入って更新が通信障害で失敗しても、まだ失効していなければ今のトークンを返す", async () => {
    const current = user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" });
    const m = manager(current, () => Promise.reject(new TypeError("Failed to fetch")));

    expect(await createTokenGetter(m)()).toBe("old");
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  describe("一時障害で失敗した後", () => {
    afterEach(() => {
      vi.useRealTimers();
    });

    it("まだ失効していなければ、間隔を空けるまで更新をやり直さず今のトークンを返す", async () => {
      vi.useFakeTimers();
      const current = user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" });
      const m = manager(current, () => Promise.reject(new TypeError("Failed to fetch")));
      const getToken = createTokenGetter(m);

      await getToken();
      expect(await getToken()).toBe("old");
      expect(m.signinSilent).toHaveBeenCalledTimes(1);

      vi.advanceTimersByTime(RETRY_INTERVAL_MS);
      expect(await getToken()).toBe("old");
      expect(m.signinSilent).toHaveBeenCalledTimes(2);
    });

    it("間隔の途中でも失効していれば更新をやり直す", async () => {
      vi.useFakeTimers();
      const m = manager(
        user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" }),
        () => Promise.reject(new TypeError("Failed to fetch")),
      );
      const getToken = createTokenGetter(m);
      await getToken();

      m.getUser.mockResolvedValue(user({ access_token: "old", expired: true, refresh_token: "r" }));
      m.signinSilent.mockResolvedValue(user({ access_token: "new", expired: false }));

      expect(await getToken()).toBe("new");
      expect(m.signinSilent).toHaveBeenCalledTimes(2);
    });
  });

  it("期限の 60 秒前に入って更新が一時障害で失敗し、その間に失効していたら例外を投げる", async () => {
    const m = manager(
      user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" }),
      () => Promise.reject(new ErrorTimeout("Network timed out")),
    );
    m.getUser
      .mockResolvedValueOnce(
        user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" }),
      )
      .mockResolvedValue(user({ access_token: "old", expired: true, refresh_token: "r" }));

    await expect(createTokenGetter(m)()).rejects.toThrow("Network timed out");
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("期限の 60 秒前に入って IdP に拒否されたら、まだ失効していなくてもユーザ情報を消して null", async () => {
    const m = manager(
      user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" }),
      () => Promise.reject(new ErrorResponse({ error: "invalid_grant" })),
    );

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.removeUser).toHaveBeenCalledTimes(1);
  });

  it("応答の検証失敗のような恒久的な失敗ではユーザ情報を消して null(再試行に閉じ込めない)", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(new Error("Subject in id_token does not match current subject")),
    );

    expect(await createTokenGetter(m)()).toBeNull();
    expect(m.removeUser).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["OAuth のエラー本文が無い 5xx", new Error("Bad Gateway (502)")],
    ["429", new Error("Too Many Requests (429): {}")],
    ["ゲートウェイの HTML", new Error("Invalid response Content-Type: text/html, from URL: x")],
  ])("%s は一時障害として例外を投げ、ユーザ情報を消さない", async (_, error) => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.reject(error),
    );

    await expect(createTokenGetter(m)()).rejects.toBe(error);
    expect(m.removeUser).not.toHaveBeenCalled();
  });

  it("期限の 60 秒前に入ったら更新する", async () => {
    const m = manager(
      user({ access_token: "old", expired: false, expires_in: 30, refresh_token: "r" }),
      () => Promise.resolve(user({ access_token: "new", expired: false, expires_in: 300 })),
    );

    expect(await createTokenGetter(m)()).toBe("new");
    expect(m.signinSilent).toHaveBeenCalledTimes(1);
  });

  it("期限まで 60 秒より長ければ更新しない", async () => {
    const m = manager(
      user({ access_token: "old", expired: false, expires_in: 120, refresh_token: "r" }),
      () => Promise.resolve(null),
    );

    expect(await createTokenGetter(m)()).toBe("old");
    expect(m.signinSilent).not.toHaveBeenCalled();
  });

  it("同時に呼ばれても更新は 1 回だけ", async () => {
    let resolve: (u: User) => void = () => {};
    const m = manager(
      user({ access_token: "old", expired: true, refresh_token: "r" }),
      () => new Promise<User>((r) => (resolve = r)),
    );
    const getToken = createTokenGetter(m);

    const pending = Promise.all([getToken(), getToken(), getToken()]);
    await vi.waitFor(() => expect(m.signinSilent).toHaveBeenCalled());
    resolve(user({ access_token: "new", expired: false }));

    expect(await pending).toEqual(["new", "new", "new"]);
    expect(m.signinSilent).toHaveBeenCalledTimes(1);
  });

  it("更新が終わった後に再び期限切れなら再度更新する", async () => {
    const m = manager(user({ access_token: "old", expired: true, refresh_token: "r" }), () =>
      Promise.resolve(user({ access_token: "new", expired: false })),
    );
    const getToken = createTokenGetter(m);

    await getToken();
    await getToken();

    expect(m.signinSilent).toHaveBeenCalledTimes(2);
  });
});

// 失敗の分類は oidc-client-ts のエラーメッセージの文面に頼っている。本物の UserManager に IdP の応答を返させ、
// ライブラリを上げて文面が変わったら(一時障害がサインアウト扱いになったら)ここで気付けるようにする。
describe("createTokenGetter と本物の oidc-client-ts", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  async function realManager(respond: () => Response) {
    vi.stubGlobal("fetch", vi.fn(() => Promise.resolve(respond())));
    const m = new UserManager({
      authority: "https://idp.example",
      client_id: "web",
      redirect_uri: "https://app.example/callback",
      metadata: {
        issuer: "https://idp.example",
        authorization_endpoint: "https://idp.example/oauth/v2/authorize",
        token_endpoint: "https://idp.example/oauth/v2/token",
      },
      automaticSilentRenew: false,
      userStore: new WebStorageStateStore({ store: new InMemoryWebStorage() }),
    });
    await m.storeUser(
      new User({
        access_token: "old",
        token_type: "Bearer",
        refresh_token: "r",
        profile: { sub: "s", iss: "https://idp.example", aud: "web", exp: 0, iat: 0 },
        expires_at: Math.floor(Date.now() / 1000) - 10,
      }),
    );
    return m;
  }

  const json = (body: unknown, status: number, statusText = "") =>
    new Response(JSON.stringify(body), {
      status,
      statusText,
      headers: { "Content-Type": "application/json" },
    });

  it.each([
    [
      "ゲートウェイの HTML の 502",
      () =>
        new Response("<html>bad gateway</html>", {
          status: 502,
          statusText: "Bad Gateway",
          headers: { "Content-Type": "text/html" },
        }),
    ],
    [
      "本文の無い 503",
      () => new Response(null, { status: 503, statusText: "Service Unavailable" }),
    ],
    ["OAuth のエラー本文が無い 429", () => json({}, 429, "Too Many Requests")],
    ["temporarily_unavailable", () => json({ error: "temporarily_unavailable" }, 503)],
  ])("%s は一時障害として例外を投げ、ユーザ情報を消さない", async (_, respond) => {
    const m = await realManager(respond);

    await expect(createTokenGetter(m)()).rejects.toThrow();
    expect(await m.getUser()).not.toBeNull();
  });

  it("invalid_grant で拒否されたらユーザ情報を消して null", async () => {
    const m = await realManager(() => json({ error: "invalid_grant" }, 400));

    expect(await createTokenGetter(m)()).toBeNull();
    expect(await m.getUser()).toBeNull();
  });
});

// サインアウトは本物の UserManager で確かめる(end_session の URL・id_token_hint・ローカルの利用者を先に消すことは
// ライブラリの振る舞いなので、上げて変わったらここで気付けるようにする)。移る先は偽の navigator で受ける
describe("createSignOut", () => {
  async function signOutManager(endSession: boolean) {
    const navigated: { url: string; userAtNavigate: User | null }[] = [];
    const store = new InMemoryWebStorage();
    const m: UserManager = new UserManager(
      {
        authority: "https://idp.example",
        client_id: "web",
        redirect_uri: "https://app.example/auth/callback",
        post_logout_redirect_uri: "https://app.example/",
        metadata: {
          issuer: "https://idp.example",
          authorization_endpoint: "https://idp.example/oauth/v2/authorize",
          token_endpoint: "https://idp.example/oauth/v2/token",
          ...(endSession ? { end_session_endpoint: "https://idp.example/oidc/v1/end_session" } : {}),
        },
        automaticSilentRenew: false,
        userStore: new WebStorageStateStore({ store }),
      },
      {
        prepare: () =>
          Promise.resolve({
            navigate: async (params: { url: string }) => {
              navigated.push({ url: params.url, userAtNavigate: await m.getUser() });
              // 本物は画面が離れるまで解決しない
              return new Promise<never>(() => {});
            },
            close: () => {},
          }),
        callback: () => Promise.resolve(),
      },
    );
    await m.storeUser(
      new User({
        access_token: "a",
        id_token: "idt",
        token_type: "Bearer",
        profile: { sub: "s", iss: "https://idp.example", aud: "web", exp: 0, iat: 0 },
        expires_at: Math.floor(Date.now() / 1000) + 3600,
      }),
    );
    return { m, navigated };
  }

  it("end_session があれば、ローカルの利用者を消してから id_token_hint と戻り先を付けて IdP へ移り、解決しない", async () => {
    const { m, navigated } = await signOutManager(true);
    let settled = false;
    void createSignOut(m)().finally(() => {
      settled = true;
    });

    await vi.waitFor(() => expect(navigated).toHaveLength(1));
    const url = new URL(navigated[0].url);
    expect(`${url.origin}${url.pathname}`).toBe("https://idp.example/oidc/v1/end_session");
    expect(url.searchParams.get("id_token_hint")).toBe("idt");
    expect(url.searchParams.get("post_logout_redirect_uri")).toBe("https://app.example/");
    expect(navigated[0].userAtNavigate).toBeNull();
    await Promise.resolve();
    expect(settled).toBe(false);
  });

  it("end_session が無ければ、ローカルの利用者を消して解決し、IdP へは移らない", async () => {
    const { m, navigated } = await signOutManager(false);

    await createSignOut(m)();

    expect(navigated).toHaveLength(0);
    expect(await m.getUser()).toBeNull();
  });

  it("IdP の設定を読めなければ例外を投げ、ローカルの利用者を残す", async () => {
    const removeUser = vi.fn();
    const signoutRedirect = vi.fn();
    const m = {
      metadataService: { getEndSessionEndpoint: () => Promise.reject(new TypeError("Failed to fetch")) },
      removeUser,
      signoutRedirect,
    };

    await expect(createSignOut(m)()).rejects.toThrow();
    expect(removeUser).not.toHaveBeenCalled();
    expect(signoutRedirect).not.toHaveBeenCalled();
  });
});
