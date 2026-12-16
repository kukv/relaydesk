import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { StrictMode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes } from "../../testing/githubRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { GithubAppCreatedPage } from "./GithubAppCreatedPage";

const ws = sampleWorkspace.id;
const conversions = "/api/github/app-manifests/conversions";
const expired = "登録できませんでした。時間が経ちすぎたか、別のタブで登録済みかもしれません。設定からやり直してください。App の持ち主が、実装用の App と違うときも登録できません。GitHub に App が残っていれば、GitHub の設定から消してください";

type Params = { body?: unknown };

function spy(routes: FakeRoutes, route?: FakeRoute) {
  const fn = vi.fn(route ?? (routes.POST?.[conversions] as FakeRoute));
  routes.POST = { ...routes.POST, [conversions]: fn };
  return fn;
}

const reject = (status: number): FakeRoute => () => {
  throw new ApiError(status, "error", "failed");
};

function setup(props: { code?: string; state?: string }, routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onDone = vi.fn();
  const onBack = vi.fn();
  render(
    <StrictMode>
      <QueryClientProvider client={client}>
        <AppContextProvider api={fakeApi(routes)} auth={auth}>
          <GithubAppCreatedPage {...props} onDone={onDone} onBack={onBack} />
        </AppContextProvider>
      </QueryClientProvider>
    </StrictMode>,
  );
  return { onDone, onBack, invalidate };
}

afterEach(() => {
  cleanup();
});

describe("GithubAppCreatedPage", () => {
  it("変換中はスピナーと文を出し、code・state で 1 回だけ変換を呼ぶ。成功したら連携を取り直してワークスペースへ移る", async () => {
    const { routes } = githubRoutes();
    let resolve: (v: unknown) => void = () => {};
    const post = spy(routes, () => new Promise((r) => (resolve = r)));
    const { onDone, invalidate } = setup({ code: "123", state: "s" }, routes);
    expect(await screen.findByText("GitHub App を登録しています…")).toBeTruthy();
    resolve({ data: { workspaceId: ws } });
    await waitFor(() => expect(onDone).toHaveBeenCalledWith(ws));
    expect(post).toHaveBeenCalledTimes(1);
    expect((post.mock.calls[0][0] as Params).body).toEqual({ code: "123", state: "s" });
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ["github", ws] });
  });

  it.each([
    [400, expired],
    [403, "App を登録する権限がありません"],
    [409, "この用途の GitHub App はすでに登録されています。GitHub に App が残っていれば、GitHub の設定から消してください"],
  ])("%i はそれぞれの文と「ワークスペースへ戻る」を出す", async (status, message) => {
    const { routes } = githubRoutes();
    spy(routes, reject(status));
    const { onDone, onBack } = setup({ code: "x", state: "s" }, routes);
    // 失敗は読み上げる(alert)
    expect((await screen.findByRole("alert")).textContent).toContain(message);
    expect(onDone).not.toHaveBeenCalled();
    await userEvent.setup().click(screen.getByRole("button", { name: "ワークスペースへ戻る" }));
    expect(onBack).toHaveBeenCalled();
  });

  it.each([
    [{ state: "s" }],
    [{ code: "x" }],
  ])("code・state が無ければ変換を呼ばず、400 と同じ文を出す(%o)", async (props) => {
    const { routes } = githubRoutes();
    const post = spy(routes);
    setup(props, routes);
    expect((await screen.findByRole("alert")).textContent).toContain(expired);
    expect(screen.getByRole("button", { name: "ワークスペースへ戻る" })).toBeTruthy();
    expect(post).not.toHaveBeenCalled();
  });

  it("ほかの失敗でも、文と「ワークスペースへ戻る」を出す", async () => {
    const { routes } = githubRoutes();
    spy(routes, reject(500));
    setup({ code: "x", state: "s" }, routes);
    expect(await screen.findByText("登録できませんでした。時間をおいてもう一度試してください")).toBeTruthy();
    expect(screen.getByRole("button", { name: "ワークスペースへ戻る" })).toBeTruthy();
  });
});
