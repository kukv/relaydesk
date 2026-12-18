import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { AppContextProvider } from "../../app/AppProviders";
import type { Auth } from "../../app/auth";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleGithubIssues, sampleProject, sampleWorkRepositories, sampleWorkspace } from "../../testing/samples";
import { ImportIssueDialog } from "./ImportIssueDialog";

afterEach(cleanup);

const ws = sampleWorkspace.id;
const [web, api] = sampleWorkRepositories;
const [issue12] = sampleGithubIssues;
const issuesPath = "/api/workspaces/{workspaceId}/projects/{projectId}/work-repositories/{repositoryId}/issues";
const importPath = "/api/workspaces/{workspaceId}/projects/{projectId}/issue-imports";

type Params = { params: { path: Record<string, string> }; body?: { workRepositoryId: string; issueNumber: number } };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string, impl?: FakeRoute) {
  const fn = vi.fn(impl ?? (routes[method]?.[path] as FakeRoute));
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function setup(routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const onOpenTask = vi.fn();
  const onOpenChange = vi.fn();
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <ImportIssueDialog
          workspaceId={ws}
          projectId={sampleProject.id}
          open
          onOpenChange={onOpenChange}
          onOpenTask={onOpenTask}
        />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { client, onOpenTask, onOpenChange };
}

const user = () => userEvent.setup();

describe("ImportIssueDialog", () => {
  it("作業リポジトリが 0 件なら、登録を促す", async () => {
    setup(projectRoutes({ workRepositories: [] }));
    expect(
      await screen.findByText("プロジェクトの設定で作業リポジトリを登録すると、Issue を取り込めます"),
    ).toBeTruthy();
    expect(screen.queryByRole("button", { name: "取り込む" })).toBeNull();
  });

  it("作業リポジトリが 1 件なら選ぶ欄を出さず、Issue を一覧する", async () => {
    setup(projectRoutes({ workRepositories: [web] }));
    expect(await screen.findByText("ログイン後にワークスペースの一覧が空になる")).toBeTruthy();
    expect(screen.queryByRole("combobox")).toBeNull();
    expect(screen.getByText(/#12/)).toBeTruthy();
    expect(screen.getAllByText(/octocat/)[0]).toBeTruthy();
  });

  it("作業リポジトリが複数なら選ぶ欄を出す", async () => {
    setup(projectRoutes({ workRepositories: [web, api] }));
    expect(await screen.findByRole("combobox", { name: "リポジトリ" })).toBeTruthy();
  });

  it("取り込み済みの行は選べず、タスクへのリンクか「取り込み済み」を出す", async () => {
    setup(projectRoutes({ workRepositories: [web] }));
    const imported = await screen.findByRole("radio", { name: /#9 / });
    expect((imported as HTMLInputElement).disabled).toBe(true);
    expect(screen.getByRole("link", { name: "WEB-1" }).getAttribute("href")).toBe(`/w/${ws}/tasks/WEB-1`);
    expect((screen.getByRole("radio", { name: /#7 / }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText("取り込み済み")).toBeTruthy();
    // 何も選んでいなければ「取り込む」は押せない
    expect((screen.getByRole("button", { name: "取り込む" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("行を選んで「取り込む」と、importIssue に作業リポジトリと番号を渡してタスクへ移る", async () => {
    const routes = projectRoutes({ workRepositories: [web] });
    const post = spy(routes, "POST", importPath);
    const { onOpenTask, onOpenChange } = setup(routes);
    const u = user();
    await u.click(await screen.findByRole("radio", { name: /#12 / }));
    await u.click(screen.getByRole("button", { name: "取り込む" }));
    await waitFor(() => expect(onOpenTask).toHaveBeenCalledWith("WEB-7"));
    expect((post.mock.calls[0][0] as Params).body).toEqual({ workRepositoryId: web.id, issueNumber: issue12.number });
    expect((post.mock.calls[0][0] as Params).params.path.projectId).toBe(sampleProject.id);
    expect(onOpenChange).toHaveBeenCalledWith(false);
  });

  it("取り込みの成功で Issue の一覧とタスクの一覧を取り直す", async () => {
    const routes = projectRoutes({ workRepositories: [web] });
    const { client } = setup(routes);
    const spyInvalidate = vi.spyOn(client, "invalidateQueries");
    const u = user();
    await u.click(await screen.findByRole("radio", { name: /#12 / }));
    await u.click(screen.getByRole("button", { name: "取り込む" }));
    await waitFor(() => {
      const keys = spyInvalidate.mock.calls.map((c) => (c[0] as { queryKey: unknown[] }).queryKey);
      expect(keys).toContainEqual(["work-repository-issues", ws, sampleProject.id, web.id]);
      expect(keys).toContainEqual(["tasks", ws, sampleProject.id]);
    });
  });

  async function failWith(error: ApiError) {
    const routes = projectRoutes({ workRepositories: [web] });
    spy(routes, "POST", importPath, () => Promise.reject(error));
    setup(routes);
    const u = user();
    await u.click(await screen.findByRole("radio", { name: /#12 / }));
    await u.click(screen.getByRole("button", { name: "取り込む" }));
    return screen.findByRole("alert");
  }

  it("Issues の権限が未承認の 400 なら、案内を出す", async () => {
    const alert = await failWith(new ApiError(400, "validation", "validation: github issues permission not granted"));
    expect(alert.textContent).toBe("GitHub の App に Issues の読み取り権限がありません。GitHub の App の設定で Issues を Read-only にし、インストール先で新しい権限を承認してください");
  });

  it.each([
    ["issue is not open", "この Issue は閉じられています"],
    ["issue is a pull request", "これはプルリクエストなので取り込めません"],
    ["unknown issue", "この Issue が見つかりません。一覧を読み直してください"],
  ])("理由が %s の 400 なら、日本語の案内に直す", async (reason, message) => {
    const alert = await failWith(new ApiError(400, "validation", `validation: ${reason}`));
    expect(alert.textContent).toBe(message);
  });

  it("409 なら、取り込み済みと伝える", async () => {
    const alert = await failWith(new ApiError(409, "conflict", "conflict"));
    expect(alert.textContent).toBe("この Issue はすでに取り込まれています");
  });

  it("それ以外の 400 なら、理由を添える", async () => {
    const alert = await failWith(new ApiError(400, "validation", "body too long"));
    expect(alert.textContent).toBe("取り込めませんでした(body too long)");
  });

  it("その他の失敗は、汎用の文言", async () => {
    const alert = await failWith(new ApiError(500, "internal", "boom"));
    expect(alert.textContent).toBe("取り込めませんでした。時間をおいてもう一度試してください");
  });

  it("Issue の一覧を読めなければ、権限の案内か汎用の文言を出す", async () => {
    const routes = projectRoutes({ workRepositories: [web] });
    spy(routes, "GET", issuesPath, () =>
      Promise.reject(new ApiError(400, "validation", "validation: github issues permission not granted")),
    );
    setup(routes);
    const alert = await screen.findByRole("alert");
    expect(within(alert).getByText(/Issues の読み取り権限がありません/)).toBeTruthy();
  });

  it.each([
    ["github not configured", "このワークスペースは GitHub と連携していません。ワークスペースの設定で GitHub App を登録してください"],
    ["unknown repository", "このリポジトリを GitHub App から読めません。App のインストール先にリポジトリが入っているか確かめてください"],
    ["issues disabled", "このリポジトリは GitHub の Issues が無効です"],
  ])("Issue の一覧が理由 %s の 400 なら、日本語の案内を出す", async (reason, message) => {
    const routes = projectRoutes({ workRepositories: [web] });
    spy(routes, "GET", issuesPath, () => Promise.reject(new ApiError(400, "validation", `validation: ${reason}`)));
    setup(routes);
    expect((await screen.findByRole("alert")).textContent).toBe(message);
  });

  it("Issue の一覧が理由の分からない 400 なら、汎用の文言を出す", async () => {
    const routes = projectRoutes({ workRepositories: [web] });
    spy(routes, "GET", issuesPath, () => Promise.reject(new ApiError(400, "validation", "validation: something else")));
    setup(routes);
    expect((await screen.findByRole("alert")).textContent).toBe("Issue を読み込めませんでした。時間をおいてもう一度試してください");
  });
});
