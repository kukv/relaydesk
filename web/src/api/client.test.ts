import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, createApi } from "./client";

function stubFetch(response: Response) {
  const fetchMock = vi.fn().mockResolvedValue(response);
  vi.stubGlobal("fetch", fetchMock);
  return fetchMock;
}

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("createApi", () => {
  it("トークンを Authorization: Bearer に載せる", async () => {
    const fetchMock = stubFetch(json(200, {}));
    const api = createApi(
      async () => "t",
      () => {},
    );

    await api.GET("/api/me");

    const request = fetchMock.mock.calls[0][0] as Request;
    expect(request.headers.get("Authorization")).toBe("Bearer t");
  });

  it("401 で onUnauthorized を呼び、status 401 の ApiError で失敗する", async () => {
    stubFetch(json(401, { code: "unauthorized", message: "no" }));
    const onUnauthorized = vi.fn();
    const api = createApi(async () => "t", onUnauthorized);

    const error = await api.GET("/api/me").catch((e: unknown) => e);

    expect(onUnauthorized).toHaveBeenCalledTimes(1);
    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).status).toBe(401);
  });

  it("403 の account_disabled で onAccountDisabled を呼び、onUnauthorized は呼ばない", async () => {
    stubFetch(json(403, { code: "account_disabled", message: "disabled" }));
    const onUnauthorized = vi.fn();
    const onAccountDisabled = vi.fn();
    const api = createApi(async () => "t", onUnauthorized, onAccountDisabled);

    const error = await api.GET("/api/me").catch((e: unknown) => e);

    expect(onAccountDisabled).toHaveBeenCalledTimes(1);
    expect(onUnauthorized).not.toHaveBeenCalled();
    expect((error as ApiError).code).toBe("account_disabled");
  });

  it("ほかの 403 では onAccountDisabled を呼ばない", async () => {
    stubFetch(json(403, { code: "forbidden", message: "no" }));
    const onAccountDisabled = vi.fn();
    const api = createApi(async () => "t", () => {}, onAccountDisabled);

    await api.GET("/api/me").catch(() => {});

    expect(onAccountDisabled).not.toHaveBeenCalled();
  });

  it("getToken が投げたらリクエストを送らずに失敗する", async () => {
    const fetchMock = stubFetch(json(200, {}));
    const onUnauthorized = vi.fn();
    const api = createApi(() => Promise.reject(new TypeError("Failed to fetch")), onUnauthorized);

    await expect(api.GET("/api/me")).rejects.toThrow("Failed to fetch");
    expect(fetchMock).not.toHaveBeenCalled();
    expect(onUnauthorized).not.toHaveBeenCalled();
  });

  it("エラーの本文の code と message を ApiError に写す", async () => {
    stubFetch(json(409, { code: "conflict", message: "x" }));
    const api = createApi(
      async () => "t",
      () => {},
    );

    const error = await api
      .POST("/api/workspaces", { body: { name: "a" } })
      .catch((e: unknown) => e);

    expect(error).toBeInstanceOf(ApiError);
    expect((error as ApiError).code).toBe("conflict");
    expect((error as ApiError).status).toBe(409);
    expect((error as ApiError).message).toBe("x");
  });
});
