import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeAll, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleAgents, sampleMembers, sampleProject, sampleWorkRepositories, sampleWorkspace } from "../../testing/samples";
import { AutofixSection } from "./AutofixSection";

const ws = sampleWorkspace.id;
const putPath = "/api/workspaces/{workspaceId}/projects/{projectId}/autofix-settings";
const [repo] = sampleWorkRepositories;
const [coder] = sampleAgents;
const ichiro = sampleMembers[1];

// Radix の Select は開くときに jsdom に無い関数を呼ぶ
beforeAll(() => {
  Element.prototype.scrollIntoView ??= () => {};
  Element.prototype.hasPointerCapture ??= () => false;
  Element.prototype.releasePointerCapture ??= () => {};
  // Radix の Switch が要素の大きさの監視に使う
  globalThis.ResizeObserver ??= class {
    observe() {}
    unobserve() {}
    disconnect() {}
  };
});

function spyPut(routes: FakeRoutes) {
  const fn = vi.fn(routes.PUT?.[putPath] as FakeRoute);
  routes.PUT = { ...routes.PUT, [putPath]: fn };
  return fn;
}

function setup(routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <AutofixSection workspaceId={ws} projectId={sampleProject.id} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

const body = (put: ReturnType<typeof vi.fn>, i = 0) => (put.mock.calls[i][0] as { body: unknown }).body;

async function choose(u: ReturnType<typeof userEvent.setup>, field: string, option: string) {
  await u.click(screen.getByRole("combobox", { name: field }));
  await u.click(await screen.findByRole("option", { name: option }));
}

afterEach(cleanup);

describe("AutofixSection", () => {
  it("オフの設定をオンにして 3 つを選んで保存すると、作業リポジトリ・エージェント・連絡先を送る", async () => {
    const routes = projectRoutes({ workRepositories: sampleWorkRepositories, agents: sampleAgents });
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const toggle = await screen.findByRole("switch", { name: "自動で直す" });
    expect(toggle.getAttribute("aria-checked")).toBe("false");
    await u.click(toggle);
    // 選び終えるまで保存できない
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    expect(save.disabled).toBe(true);
    await choose(u, "作業リポジトリ", repo.fullName);
    await choose(u, "直すエージェント", coder.displayName);
    await choose(u, "連絡先の人", ichiro.displayName);
    await u.click(save);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({
      enabled: true,
      workRepositoryId: repo.id,
      agentId: coder.id,
      contactUserId: ichiro.principal.id,
    });
  });

  it("連絡先の候補はサーバが返す人をそのまま出す(書けるかは web で絞らない)", async () => {
    const routes = projectRoutes({ workRepositories: sampleWorkRepositories, agents: sampleAgents });
    setup(routes);
    const u = userEvent.setup();
    await u.click(await screen.findByRole("switch", { name: "自動で直す" }));
    await u.click(screen.getByRole("combobox", { name: "連絡先の人" }));
    const names = (await screen.findAllByRole("option")).map((o) => o.textContent);
    expect(names).toEqual(sampleMembers.map((m) => m.displayName));
  });

  it("今の連絡先とエージェントが候補に無くても(見られなくなった・Viewer に下がった)、メンバーの名前で出す", async () => {
    const viewer = sampleMembers[2];
    const routes = projectRoutes({
      workRepositories: sampleWorkRepositories,
      agents: sampleAgents,
      autofix: {
        enabled: true,
        workRepositoryId: repo.id,
        agentId: coder.id,
        contactUserId: viewer.principal.id,
        warnings: ["agent_not_visible", "contact_cannot_write"],
      },
    });
    routes.GET = {
      ...routes.GET,
      "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": () => ({
        data: { members: sampleMembers.slice(0, 2), teams: [] },
      }),
    };
    setup(routes);
    await screen.findByText(/連絡先の人がこのプロジェクトのタスクを書けません/);
    await waitFor(() =>
      expect(screen.getByRole("combobox", { name: "連絡先の人" }).textContent).toContain(viewer.displayName),
    );
    expect(screen.getByRole("combobox", { name: "直すエージェント" }).textContent).toContain(coder.displayName);
    expect(screen.queryByText("見つからない人")).toBeNull();
    expect(screen.queryByText("見つからないエージェント")).toBeNull();
  });

  it("保存した値と同じに戻したら保存できない", async () => {
    const routes = projectRoutes({
      workRepositories: sampleWorkRepositories,
      agents: sampleAgents,
      autofix: { enabled: true, workRepositoryId: repo.id, agentId: coder.id, contactUserId: ichiro.principal.id },
    });
    setup(routes);
    const u = userEvent.setup();
    const toggle = await screen.findByRole("switch", { name: "自動で直す" });
    const save = screen.getByRole("button", { name: "保存" }) as HTMLButtonElement;
    await choose(u, "連絡先の人", sampleMembers[0].displayName);
    expect(save.disabled).toBe(false);
    await choose(u, "連絡先の人", ichiro.displayName);
    expect(save.disabled).toBe(true);
    await u.click(toggle);
    await u.click(toggle);
    expect(save.disabled).toBe(true);
  });

  it("オンの設定をオフにして保存すると、オフだけを送る", async () => {
    const routes = projectRoutes({
      workRepositories: sampleWorkRepositories,
      agents: sampleAgents,
      autofix: { enabled: true, workRepositoryId: repo.id, agentId: coder.id, contactUserId: ichiro.principal.id },
    });
    const put = spyPut(routes);
    setup(routes);
    const u = userEvent.setup();
    const toggle = await screen.findByRole("switch", { name: "自動で直す" });
    expect(toggle.getAttribute("aria-checked")).toBe("true");
    await u.click(toggle);
    await u.click(screen.getByRole("button", { name: "保存" }));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect(body(put)).toEqual({ enabled: false });
  });

  it("候補を読み込むまでは、選んだ値を「見つからない」とせず、メンバーの名前で出す", async () => {
    const routes = projectRoutes({
      workRepositories: sampleWorkRepositories,
      agents: sampleAgents,
      autofix: { enabled: true, workRepositoryId: repo.id, agentId: coder.id, contactUserId: ichiro.principal.id },
    });
    routes.GET = { ...routes.GET, "/api/workspaces/{workspaceId}/projects/{projectId}/mention-candidates": pendingRoute };
    setup(routes);
    const agentField = await screen.findByRole("combobox", { name: "直すエージェント" });
    await waitFor(() => expect(agentField.textContent).toContain(coder.displayName));
    expect(screen.queryByText("見つからないエージェント")).toBeNull();
    expect(screen.queryByText("見つからない人")).toBeNull();
  });

  it("サーバが返した警告を出す", async () => {
    setup(
      projectRoutes({
        workRepositories: sampleWorkRepositories,
        agents: sampleAgents,
        autofix: {
          enabled: true,
          workRepositoryId: repo.id,
          agentId: coder.id,
          contactUserId: ichiro.principal.id,
          warnings: ["agent_not_visible", "contact_cannot_write"],
        },
      }),
    );
    expect(await screen.findByText(/選んだエージェントがこのプロジェクトを見られません/)).toBeTruthy();
    expect(screen.getByText(/連絡先の人がこのプロジェクトのタスクを書けません/)).toBeTruthy();
  });
});
