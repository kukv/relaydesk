import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { AppContextProvider } from "../../app/AppProviders";
import type { Auth } from "../../app/auth";
import { clearNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { OAuthConsentPage } from "./OAuthConsentPage";

const getPath = "/api/oauth/requests/{requestId}";
const approvePath = "/api/oauth/requests/{requestId}/approve";
const denyPath = "/api/oauth/requests/{requestId}/deny";

const request = { id: "r1", clientName: "Claude Code", redirectHost: "localhost:53682", destination: "local" };

function setup(
  routes: FakeRoutes,
  requestId: string | null = "r1",
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } }),
) {
  const onRedirect = vi.fn();
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <OAuthConsentPage requestId={requestId ?? undefined} onRedirect={onRedirect} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { onRedirect };
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("OAuthConsentPage", () => {
  it("許可すると approve を呼んで redirectTo へ移る", async () => {
    const approve = vi.fn(() => ({ data: { redirectTo: "http://localhost:53682/cb?code=c&state=s" } }));
    const { onRedirect } = setup({
      GET: { [getPath]: () => ({ data: request }) },
      POST: { [approvePath]: approve },
    });
    await userEvent.click(await screen.findByRole("button", { name: "許可する" }));
    await vi.waitFor(() => expect(onRedirect).toHaveBeenCalledWith("http://localhost:53682/cb?code=c&state=s"));
    expect(approve).toHaveBeenCalledWith(expect.objectContaining({ params: { path: { requestId: "r1" } } }));
  });

  it("戻り先が loopback なら「この PC で動いているアプリ」を主に出し、名乗っている名前とホストを従に出す", async () => {
    setup({ GET: { [getPath]: () => ({ data: request }) } });
    expect(await screen.findByText("この PC で動いているアプリ")).toBeTruthy();
    expect(screen.getByText("アプリが名乗っている名前: Claude Code")).toBeTruthy();
    expect(screen.getByText("localhost:53682")).toBeTruthy();
    expect(screen.queryByText("Claude(Anthropic のクラウド)")).toBeNull();
  });

  it("戻り先が claude.ai なら「Claude(Anthropic のクラウド)」を出す", async () => {
    setup({
      GET: {
        [getPath]: () => ({ data: { ...request, clientName: "Claude", redirectHost: "claude.ai", destination: "claude" } }),
      },
    });
    expect(await screen.findByText("Claude(Anthropic のクラウド)")).toBeTruthy();
    expect(screen.getByText("アプリが名乗っている名前: Claude")).toBeTruthy();
    expect(screen.queryByText("この PC で動いているアプリ")).toBeNull();
  });

  it("名前で Claude を名乗っても、戻り先が loopback なら Claude のクラウドとは出さない", async () => {
    setup({ GET: { [getPath]: () => ({ data: { ...request, clientName: "Claude(Anthropic のクラウド)" } }) } });
    expect(await screen.findByText("この PC で動いているアプリ")).toBeTruthy();
    expect(screen.getByText("アプリが名乗っている名前: Claude(Anthropic のクラウド)")).toBeTruthy();
    expect(screen.queryByText("Claude(Anthropic のクラウド)")).toBeNull();
  });

  it("名前はアプリが自由に名乗れるという注記を添える", async () => {
    setup({ GET: { [getPath]: () => ({ data: request }) } });
    expect(
      await screen.findByText("名前はアプリが自由に名乗れます。戻り先に心当たりが無ければ拒否してください"),
    ).toBeTruthy();
  });

  it("拒否すると deny を呼んで redirectTo へ移る", async () => {
    const approve = vi.fn();
    const { onRedirect } = setup({
      GET: { [getPath]: () => ({ data: request }) },
      POST: {
        [approvePath]: approve,
        [denyPath]: () => ({ data: { redirectTo: "http://localhost:53682/cb?error=access_denied&state=s" } }),
      },
    });
    await userEvent.click(await screen.findByRole("button", { name: "拒否する" }));
    await vi.waitFor(() =>
      expect(onRedirect).toHaveBeenCalledWith("http://localhost:53682/cb?error=access_denied&state=s"),
    );
    expect(approve).not.toHaveBeenCalled();
  });

  it("申請が 404 なら再試行せず、すぐに期限切れか処理済みの案内を出す", async () => {
    const get = vi.fn(() => {
      throw new ApiError(404, "not_found", "not found");
    });
    // 本番(main.tsx)と同じく再試行が既定の QueryClient で描く。再試行すると、findByText の待ち時間内には出ない
    setup({ GET: { [getPath]: get } }, "r1", new QueryClient());
    expect(await screen.findByText("この承認の依頼は期限切れか、すでに処理されました")).toBeTruthy();
    expect(get).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "許可する" })).toBeNull();
  });

  it("許可を押した時点で 404 になっていたら、同じ案内に切り替える", async () => {
    const { onRedirect } = setup({
      GET: { [getPath]: () => ({ data: request }) },
      POST: {
        [approvePath]: () => {
          throw new ApiError(404, "not_found", "not found");
        },
      },
    });
    await userEvent.click(await screen.findByRole("button", { name: "許可する" }));
    expect(await screen.findByText("この承認の依頼は期限切れか、すでに処理されました")).toBeTruthy();
    expect(onRedirect).not.toHaveBeenCalled();
  });

  it("request が無い URL は期限切れの案内を出す(API は呼ばない)", async () => {
    setup({}, null);
    expect(await screen.findByText("この承認の依頼は期限切れか、すでに処理されました")).toBeTruthy();
  });

  it("読み込みに失敗したら再試行を出す", async () => {
    setup({
      GET: {
        [getPath]: () => {
          throw new Error("network");
        },
      },
    });
    expect(await screen.findByRole("button", { name: "再試行" })).toBeTruthy();
  });
});
