import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ReactNode } from "react";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { githubRoutes, sampleRepositories } from "../../testing/githubRoutes";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { ProjectSettingsTab } from "./ProjectSettingsTab";
import { RepositoriesSection } from "./RepositoriesSection";

const ws = sampleWorkspace.id;
const pid = sampleProject.id;
const [api, docs, web] = sampleRepositories;
const putPath = "/api/workspaces/{workspaceId}/projects/{projectId}/repositories";

type Params = { body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

const bodyOf = (fn: ReturnType<typeof vi.fn>, call = 0) => (fn.mock.calls[call][0] as Params).body;

function setup(ui: ReactNode, routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        {ui}
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

const user = () => userEvent.setup();
const section = () => screen.findByRole("region", { name: "リポジトリ" });
const row = async (name: string) =>
  within(await screen.findByRole("list", { name: "紐づけたリポジトリ" }))
    .getAllByRole("listitem")
    .find((li) => li.textContent?.includes(name)) as HTMLElement;

// Radix の Popover が開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
});

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("RepositoriesSection", () => {
  it("紐づけたリポジトリに「既定」の印を付けて出す", async () => {
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, githubRoutes().routes);
    const r = await row(web.fullName);
    expect(within(r).getByText("既定")).toBeTruthy();
  });

  it("最初に足したリポジトリは既定にし、次からは既定にせず末尾に足す", async () => {
    const routes = githubRoutes({ projectRepositories: [] }).routes;
    const put = spy(routes, "PUT", putPath);
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, routes);
    const u = user();
    await u.click(within(await section()).getByRole("button", { name: "リポジトリを追加" }));
    await u.click(within(await screen.findByRole("dialog", { name: "リポジトリを追加" })).getByRole("option", { name: api.fullName }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ repositories: [{ id: api.id, isDefault: true }] });

    await row(api.fullName);
    await u.click(within(await section()).getByRole("button", { name: "リポジトリを追加" }));
    const picker = await screen.findByRole("dialog", { name: "リポジトリを追加" });
    // 紐づけ済みは候補に出ない
    expect(within(picker).queryByRole("option", { name: api.fullName })).toBeNull();
    await u.click(within(picker).getByRole("option", { name: docs.fullName }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
    expect(bodyOf(put, 1)).toEqual({
      repositories: [
        { id: api.id, isDefault: true },
        { id: docs.id, isDefault: false },
      ],
    });
  });

  it("「既定にする」で、そのリポジトリだけを既定にして全体を送る", async () => {
    const routes = githubRoutes({
      projectRepositories: [
        { repository: api, isDefault: true },
        { repository: web, isDefault: false },
      ],
    }).routes;
    const put = spy(routes, "PUT", putPath);
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, routes);
    const r = await row(web.fullName);
    // 既定の行には「既定にする」が無い
    expect(within(await row(api.fullName)).queryByRole("button", { name: "既定にする" })).toBeNull();
    await user().click(within(r).getByRole("button", { name: "既定にする" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({
      repositories: [
        { id: api.id, isDefault: false },
        { id: web.id, isDefault: true },
      ],
    });
  });

  it("既定を外すと、残りの先頭を既定にして送る", async () => {
    const routes = githubRoutes({
      projectRepositories: [
        { repository: api, isDefault: true },
        { repository: docs, isDefault: false },
        { repository: web, isDefault: false },
      ],
    }).routes;
    const put = spy(routes, "PUT", putPath);
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, routes);
    await user().click(within(await row(api.fullName)).getByRole("button", { name: "外す" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({
      repositories: [
        { id: docs.id, isDefault: true },
        { id: web.id, isDefault: false },
      ],
    });
  });

  it("最後の 1 つを外すと空で送る", async () => {
    const routes = githubRoutes().routes;
    const put = spy(routes, "PUT", putPath);
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, routes);
    await user().click(within(await row(web.fullName)).getByRole("button", { name: "外す" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(bodyOf(put)).toEqual({ repositories: [] });
  });

  it("変えられない人(参加者)には操作を出さない", async () => {
    setup(<RepositoriesSection workspaceId={ws} projectId={pid} />, githubRoutes({ canEdit: false }).routes);
    const r = await row(web.fullName);
    expect(within(r).getByText("既定")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "リポジトリを追加" })).toBeNull();
    expect(within(r).queryByRole("button", { name: "外す" })).toBeNull();
  });

  it("ワークスペースにリポジトリが無ければ GitHub 連携へ案内する", async () => {
    setup(
      <RepositoriesSection workspaceId={ws} projectId={pid} />,
      githubRoutes({ repositories: [], projectRepositories: [] }).routes,
    );
    expect(await screen.findByText("GitHub 連携でリポジトリを追加してください")).toBeTruthy();
  });

  it("プロジェクトの設定タブに出す。連携が無効なら出さない", async () => {
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, projectRoutes());
    expect(await section()).toBeTruthy();
    cleanup();
    const routes = projectRoutes({ github: { enabled: false } });
    const integration = spy(routes, "GET", "/api/workspaces/{workspaceId}/github");
    setup(<ProjectSettingsTab workspaceId={ws} projectId={pid} />, routes);
    expect(await screen.findByRole("region", { name: "オーナー" })).toBeTruthy();
    await waitFor(() => expect(integration).toHaveBeenCalled());
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(screen.queryByRole("region", { name: "リポジトリ" })).toBeNull();
  });
});
