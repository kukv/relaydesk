import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { ApiError } from "../../api/client";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { samplePullRequests } from "../../testing/githubRoutes";
import { sampleTasks, sampleWorkspace } from "../../testing/samples";
import { taskRoutes } from "../../testing/taskRoutes";
import { PullRequestsSection } from "./PullRequestsSection";

const ws = sampleWorkspace.id;
const [, task2] = sampleTasks;
const [open, , merged] = samplePullRequests;
const list = "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests";
const one = "/api/workspaces/{workspaceId}/tasks/{taskId}/pull-requests/{pullRequestId}";

type Params = { params: { path: Record<string, string> }; body?: unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function setup(routes: FakeRoutes, canEdit = true) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <PullRequestsSection workspaceId={ws} task={task2} canEdit={canEdit} />
        <NoticeProbe />
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

function NoticeProbe() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

const notice = () => screen.getByTestId("notice").textContent;

const user = () => userEvent.setup();

async function unlinkOpen(s: HTMLElement) {
  await user().click(
    await within(s).findByRole("button", { name: `${open.repository} #${open.number} のメニュー` }),
  );
  await user().click(await screen.findByRole("menuitem", { name: "紐づけを外す" }));
}

async function section() {
  return screen.findByRole("region", { name: "プルリクエスト" });
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("PullRequestsSection", () => {
  it("行は「リポジトリ #番号 タイトル」と状態・レビュー・CI の印。リンクは GitHub を新しいタブで開く", async () => {
    setup(taskRoutes({ pullRequests: samplePullRequests }).routes);
    const s = await section();
    const rows = await within(s).findAllByRole("listitem");
    expect(rows).toHaveLength(4);

    const link = within(rows[0]).getByRole("link", { name: `${open.repository} #${open.number} ${open.title}` });
    expect(link.getAttribute("href")).toBe(open.url);
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noreferrer");

    // open: 承認・CI 成功 / draft: CI 実行中 / merged: 変更の要求・CI 失敗 / closed: レビューも CI も無し
    expect(rows[0].textContent).toContain("オープン");
    expect(rows[0].textContent).toContain("承認");
    expect(rows[0].textContent).toContain("成功");
    expect(rows[1].textContent).toContain("ドラフト");
    expect(rows[1].textContent).toContain("実行中");
    expect(rows[2].textContent).toContain("マージ済み");
    expect(rows[2].textContent).toContain("変更の要求");
    expect(rows[2].textContent).toContain("失敗");
    expect(rows[3].textContent).toContain("クローズ");
    expect(rows[3].textContent).not.toContain("承認");
    expect(rows[3].textContent).not.toContain("成功");
    expect(rows[3].textContent).not.toContain("失敗");
    expect(rows[3].textContent).not.toContain("実行中");
  });

  it("参照の PR には「参照」の印を出し、閉じる PR には出さない", async () => {
    const refs = { ...samplePullRequests[1], kind: "refs" as const };
    setup(taskRoutes({ pullRequests: [samplePullRequests[0], refs] }).routes);
    const rows = await within(await section()).findAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).not.toContain("参照");
    expect(rows[1].textContent).toContain("参照");
  });

  it("URL を入れて紐づけると POST し、一覧に加わる", async () => {
    const server = taskRoutes({ pullRequests: [] });
    const post = spy(server.routes, "POST", list);
    setup(server.routes);
    const s = await section();
    expect(await within(s).findByText("紐づいた PR はありません")).toBeTruthy();
    await user().click(within(s).getByRole("button", { name: "PR を紐づける" }));
    const url = "https://github.com/relaydesk-org/web/pull/77";
    await user().type(await screen.findByRole("textbox", { name: "PR の URL" }), url);
    await user().click(screen.getByRole("button", { name: "紐づける" }));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    const call = post.mock.calls[0][0] as Params;
    expect(call.params.path.taskId).toBe(task2.id);
    expect(call.body).toEqual({ url });
    expect(await within(s).findByRole("link", { name: /^relaydesk-org\/web #77 / })).toBeTruthy();
    expect(screen.queryByRole("textbox", { name: "PR の URL" })).toBeNull();
  });

  it("紐づけられない URL(400)なら文を出し、入力を残す", async () => {
    setup(taskRoutes({ pullRequests: [] }).routes);
    const s = await section();
    await user().click(await within(s).findByRole("button", { name: "PR を紐づける" }));
    const input = await screen.findByRole("textbox", { name: "PR の URL" });
    await user().type(input, "https://example.com/x");
    await user().click(screen.getByRole("button", { name: "紐づける" }));
    expect(
      await screen.findByText(
        "この URL の PR を紐づけられません。GitHub App を入れたアカウントの PR の URL を入れてください",
      ),
    ).toBeTruthy();
    expect((input as HTMLInputElement).value).toBe("https://example.com/x");
  });

  it("行のメニューの「紐づけを外す」で DELETE し、一覧から消える", async () => {
    const server = taskRoutes({ pullRequests: [open, merged] });
    const remove = spy(server.routes, "DELETE", one);
    setup(server.routes);
    const s = await section();
    await user().click(
      await within(s).findByRole("button", { name: `${open.repository} #${open.number} のメニュー` }),
    );
    await user().click(await screen.findByRole("menuitem", { name: "紐づけを外す" }));
    await waitFor(() => expect(remove).toHaveBeenCalledTimes(1));
    const call = remove.mock.calls[0][0] as Params;
    expect(call.params.path).toMatchObject({ taskId: task2.id, pullRequestId: open.id });
    await waitFor(() => expect(within(s).getAllByRole("listitem")).toHaveLength(1));
  });

  it("外すときの 404 は、見られなくなった文を出して一覧を取り直す", async () => {
    const server = taskRoutes({ pullRequests: [open, merged] });
    server.routes.DELETE = {
      ...server.routes.DELETE,
      [one]: () => {
        throw new ApiError(404, "not_found", "not found");
      },
    };
    const get = spy(server.routes, "GET", list);
    setup(server.routes);
    const s = await section();
    await within(s).findAllByRole("listitem");
    expect(get).toHaveBeenCalledTimes(1);
    await unlinkOpen(s);
    await waitFor(() => expect(notice()).toBe("この PR は見られなくなりました"));
    await waitFor(() => expect(get).toHaveBeenCalledTimes(2));
  });

  it("一覧を読めなければ失敗の文を出す。取り直しの失敗では、読めている一覧を残す", async () => {
    const failing = taskRoutes({ pullRequests: [open] });
    failing.routes.GET = {
      ...failing.routes.GET,
      [list]: () => {
        throw new ApiError(500, "internal", "failed");
      },
    };
    setup(failing.routes);
    expect(await within(await section()).findByText("PR を読み込めませんでした")).toBeTruthy();
    cleanup();

    const server = taskRoutes({ pullRequests: [open, merged] });
    const first = server.routes.GET?.[list] as FakeRoute;
    let calls = 0;
    server.routes.GET = {
      ...server.routes.GET,
      [list]: (init) => {
        calls++;
        if (calls > 1) throw new ApiError(500, "internal", "failed");
        return first(init);
      },
    };
    server.routes.DELETE = {
      ...server.routes.DELETE,
      [one]: () => {
        throw new ApiError(404, "not_found", "not found");
      },
    };
    setup(server.routes);
    const s = await section();
    await within(s).findAllByRole("listitem");
    await unlinkOpen(s);
    await waitFor(() => expect(calls).toBe(2));
    await new Promise((r) => setTimeout(r, 0));
    expect(within(s).getAllByRole("listitem")).toHaveLength(2);
    expect(within(s).queryByText("PR を読み込めませんでした")).toBeNull();
  });

  it("書き込めない人(Viewer)には紐づけの入力と行のメニューを出さない", async () => {
    setup(taskRoutes({ pullRequests: [open] }).routes, false);
    const s = await section();
    await within(s).findByRole("link", { name: `${open.repository} #${open.number} ${open.title}` });
    expect(within(s).queryByRole("button", { name: "PR を紐づける" })).toBeNull();
    expect(within(s).queryByRole("button", { name: /のメニュー$/ })).toBeNull();
  });

  it("GitHub 連携が無効なら節を出さない", async () => {
    const server = taskRoutes({ pullRequests: [open], github: { enabled: false } });
    const get = spy(server.routes, "GET", list);
    const github = spy(server.routes, "GET", "/api/workspaces/{workspaceId}/github");
    setup(server.routes);
    // 連携の有無を取り終えても出さない
    await waitFor(() => expect(github).toHaveBeenCalled());
    await new Promise((r) => setTimeout(r, 0));
    expect(screen.queryByRole("region", { name: "プルリクエスト" })).toBeNull();
    expect(get).not.toHaveBeenCalled();
  });

  it("App が無いワークスペースでは、節と一覧は出すが URL の入力を出さない", async () => {
    setup(taskRoutes({ pullRequests: [open], github: { app: null } }).routes);
    const s = await section();
    await within(s).findByRole("link", { name: `${open.repository} #${open.number} ${open.title}` });
    expect(within(s).queryByRole("button", { name: "PR を紐づける" })).toBeNull();
    expect(screen.queryByRole("textbox", { name: "PR の URL" })).toBeNull();
    // 行のメニュー(紐づけを外す)は残す
    expect(within(s).getByRole("button", { name: `${open.repository} #${open.number} のメニュー` })).toBeTruthy();
  });
});
