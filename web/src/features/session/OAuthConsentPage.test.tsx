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

function setup(routes: FakeRoutes, requestId: string | null = "r1") {
  const onRedirect = vi.fn();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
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
  it("クライアント名と戻り先のホストを見せ、許可すると approve を呼んで redirectTo へ移る", async () => {
    const approve = vi.fn(() => ({ data: { redirectTo: "http://localhost:53682/cb?code=c&state=s" } }));
    const { onRedirect } = setup({
      GET: { [getPath]: () => ({ data: request }) },
      POST: { [approvePath]: approve },
    });
    expect(
      await screen.findByText(
        "Claude Code が、あなたとして relaydesk のタスクを読み書きできるようにします(戻り先: localhost:53682)",
      ),
    ).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "許可する" }));
    await vi.waitFor(() => expect(onRedirect).toHaveBeenCalledWith("http://localhost:53682/cb?code=c&state=s"));
    expect(approve).toHaveBeenCalledWith(expect.objectContaining({ params: { path: { requestId: "r1" } } }));
  });

  it("アプリの名前はアプリが名乗ったものだという注記を添える", async () => {
    setup({ GET: { [getPath]: () => ({ data: request }) } });
    expect(await screen.findByText("アプリが名乗った名前です。心当たりが無ければ拒否してください")).toBeTruthy();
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

  it("申請が 404 なら期限切れか処理済みの案内を出す", async () => {
    setup({
      GET: {
        [getPath]: () => {
          throw new ApiError(404, "not_found", "not found");
        },
      },
    });
    expect(await screen.findByText("この承認の依頼は期限切れか、すでに処理されました")).toBeTruthy();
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
