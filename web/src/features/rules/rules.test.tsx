import type { DragEndEvent } from "@dnd-kit/core";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import type { ComponentProps, ReactNode } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { ruleRoutes } from "../../testing/ruleRoutes";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleProjectRules,
  sampleProperties,
  sampleRuleRuns,
  sampleStatuses,
  sampleTeams,
  sampleWorkspace,
  sampleWorkspaceRules,
} from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { WorkflowTab } from "../project/WorkflowTab";
import { SettingsLayout } from "../settings/SettingsLayout";
import { RuleList } from "./RuleList";

// 並べ替えは DndContext の onDragEnd を横取りして直接呼ぶ(settings.test.tsx と同じ)
const dnd = vi.hoisted(() => ({ onDragEnd: new Map<string, ((e: DragEndEvent) => void) | undefined>() }));
vi.mock("@dnd-kit/core", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@dnd-kit/core")>();
  function DndContext(props: ComponentProps<typeof actual.DndContext>) {
    dnd.onDragEnd.set(String(props.id), props.onDragEnd);
    return <actual.DndContext {...props} />;
  }
  return { ...actual, DndContext };
});

type RuleRun = components["schemas"]["RuleRun"];
type Params = { params: { path: Record<string, string>; query?: Record<string, unknown> }; body?: unknown };

const ws = sampleWorkspace.id;
const pid = sampleProject.id;
const [cancelRule, brokenRule] = sampleWorkspaceRules;
const [projectRule] = sampleProjectRules;

// ルールの文に要る定義の一覧
const catalogRoutes: FakeRoutes["GET"] = {
  "/api/workspaces/{workspaceId}/statuses": () => ({ data: sampleStatuses }),
  "/api/workspaces/{workspaceId}/labels": () => ({ data: sampleLabels }),
  "/api/workspaces/{workspaceId}/properties": () => ({ data: sampleProperties }),
  "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
  "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
};

function routesWith(runs?: RuleRun[]): FakeRoutes {
  const rules = ruleRoutes({ runs });
  return { ...rules, GET: { ...catalogRoutes, ...rules.GET } };
}

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const fn = vi.fn(routes[method]?.[path] as FakeRoute);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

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

function list(props: Partial<ComponentProps<typeof RuleList>> = {}, routes = routesWith()) {
  setup(
    <RuleList workspaceId={ws} canEdit onCreate={vi.fn()} onEdit={vi.fn()} onNavigate={vi.fn()} {...props} />,
    routes,
  );
  return routes;
}

const user = () => userEvent.setup();

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("RuleList", () => {
  it("ルールを並び順に、トリガー・アクションの文と一緒に出す", async () => {
    list();
    const rows = await screen.findAllByRole("listitem");
    expect(rows[0].textContent).toContain(cancelRule.name);
    expect(rows[0].textContent).toContain("ステータスが Cancel(分類)になったとき");
    expect(rows[0].textContent).toContain("子タスクのステータスを Cancel(分類)にする");
    expect(rows[1].textContent).toContain(brokenRule.name);
  });

  it("ワークスペースの層にもプロジェクトの層にも、ルールが起こした変更ではほかのルールが動かないことを出す", async () => {
    list();
    expect(await screen.findByText(/各プロジェクトのルールより先に動きます。ルールが起こした変更では、ほかのルールは動きません/)).toBeTruthy();
    cleanup();
    list({ projectId: pid });
    expect(await screen.findByText("ルールが起こした変更では、ほかのルールは動きません")).toBeTruthy();
  });

  it("切り替えると enabled だけを PATCH で送る", async () => {
    const routes = routesWith();
    const patch = spy(routes, "PATCH", "/api/workspaces/{workspaceId}/rules/{ruleId}");
    list({}, routes);
    const toggle = await screen.findByRole("switch", { name: cancelRule.name });
    expect(toggle.getAttribute("aria-checked")).toBe("true");
    await user().click(toggle);
    await waitFor(() => expect(patch).toHaveBeenCalledTimes(1));
    const call = patch.mock.calls[0][0] as Params;
    expect(call.params.path.ruleId).toBe(cancelRule.id);
    expect(call.body).toEqual({ enabled: false });
    await waitFor(() => expect(screen.getByRole("switch", { name: cancelRule.name }).getAttribute("aria-checked")).toBe("false"));
  });

  it("壊れたルールに「動いていません」と理由を出す", async () => {
    list();
    const row = (await screen.findByText(brokenRule.name)).closest("li") as HTMLElement;
    const mark = within(row).getByText("動いていません");
    expect(mark.closest("[title]")?.getAttribute("title")).toBe("使っているラベルが削除されました");
    expect(within(screen.getByText(cancelRule.name).closest("li") as HTMLElement).queryByText("動いていません")).toBeNull();
  });

  it("並べ替えると層の並べ替えの API に ID の並びを送る", async () => {
    const routes = routesWith();
    const put = spy(routes, "PUT", "/api/workspaces/{workspaceId}/rules/order");
    list({}, routes);
    await screen.findByText(cancelRule.name);
    act(() =>
      dnd.onDragEnd.get("rule-list")?.({ active: { id: brokenRule.id }, over: { id: cancelRule.id } } as unknown as DragEndEvent),
    );
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    expect((put.mock.calls[0][0] as Params).body).toEqual({ ids: [brokenRule.id, cancelRule.id] });
  });

  const rowNames = () => screen.getAllByRole("listitem").map((li) => li.textContent ?? "");
  const drop = (active: string, over: string) =>
    act(() => dnd.onDragEnd.get("rule-list")?.({ active: { id: active }, over: { id: over } } as unknown as DragEndEvent));

  it("並べ替えは API の返事を待たずに並びを変え、返事を待つ間の 2 回目の並べ替えも順に送る", async () => {
    const routes = routesWith();
    const original = routes.PUT?.["/api/workspaces/{workspaceId}/rules/order"] as FakeRoute;
    const releases: (() => void)[] = [];
    const put = vi.fn(
      (init: unknown) =>
        new Promise((resolve) => {
          releases.push(() => resolve(original(init)));
        }),
    );
    routes.PUT = { ...routes.PUT, "/api/workspaces/{workspaceId}/rules/order": put };
    list({}, routes);
    await screen.findByText(cancelRule.name);

    drop(brokenRule.id, cancelRule.id);
    // 返事の前に並びが変わる
    await waitFor(() => expect(rowNames()[0]).toContain(brokenRule.name));
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));

    // 1 回目の返事を待つ間にもう一度動かすと、その並びも見せ、1 回目の後に送る
    drop(cancelRule.id, brokenRule.id);
    await waitFor(() => expect(rowNames()[0]).toContain(cancelRule.name));
    expect(put).toHaveBeenCalledTimes(1);
    act(() => releases[0]());
    await waitFor(() => expect(put).toHaveBeenCalledTimes(2));
    // 1 回目の後の取り直しで、2 回目の並びが前に戻らない
    await new Promise((r) => setTimeout(r, 50));
    expect(rowNames()[0]).toContain(cancelRule.name);
    expect((put.mock.calls[1][0] as Params).body).toEqual({ ids: [cancelRule.id, brokenRule.id] });
    act(() => releases[1]());
    await waitFor(() => expect(rowNames()[0]).toContain(cancelRule.name));
  });

  it("並べ替えに失敗したら元の並びに戻して知らせる", async () => {
    const routes = routesWith();
    const put = vi.fn(() => Promise.reject(new ApiError(500, "internal", "boom")));
    routes.PUT = { ...routes.PUT, "/api/workspaces/{workspaceId}/rules/order": put };
    function NoticeProbe() {
      return <p data-testid="notice">{useNotice()?.message}</p>;
    }
    setup(
      <>
        <RuleList workspaceId={ws} canEdit onCreate={vi.fn()} onEdit={vi.fn()} onNavigate={vi.fn()} />
        <NoticeProbe />
      </>,
      routes,
    );
    await screen.findByText(cancelRule.name);
    drop(brokenRule.id, cancelRule.id);
    await waitFor(() => expect(put).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.getByTestId("notice").textContent).toContain("ルールを並べ替えられませんでした"));
    expect(rowNames()[0]).toContain(cancelRule.name);
  });

  it("追加と編集を呼ぶ側へ渡す", async () => {
    const onCreate = vi.fn();
    const onEdit = vi.fn();
    list({ onCreate, onEdit });
    await screen.findByText(cancelRule.name);
    await user().click(screen.getByRole("button", { name: "ルールを追加" }));
    expect(onCreate).toHaveBeenCalledTimes(1);
    await user().click(screen.getByRole("button", { name: `${cancelRule.name} のメニュー` }));
    await user().click(await screen.findByRole("menuitem", { name: "編集" }));
    expect(onEdit).toHaveBeenCalledWith(expect.objectContaining({ id: cancelRule.id }));
  });

  it("確かめてから削除する", async () => {
    const routes = routesWith();
    const del = spy(routes, "DELETE", "/api/workspaces/{workspaceId}/rules/{ruleId}");
    list({}, routes);
    await screen.findByText(cancelRule.name);
    await user().click(screen.getByRole("button", { name: `${brokenRule.name} のメニュー` }));
    await user().click(await screen.findByRole("menuitem", { name: "削除" }));
    await user().click(within(screen.getByRole("dialog")).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    await waitFor(() => expect(screen.queryByText(brokenRule.name)).toBeNull());
  });

  it("変えられないルール(rule.canEdit が false)・追加できない層では、切り替え・並べ替え・追加・メニューを出さず、無効は文で出す", async () => {
    const rules = ruleRoutes({ canEditWorkspace: false });
    list({ canEdit: false }, { ...rules, GET: { ...catalogRoutes, ...rules.GET } });
    await screen.findByText(cancelRule.name);
    expect(screen.queryByRole("switch")).toBeNull();
    expect(screen.queryByRole("button", { name: /を並べ替え$/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "ルールを追加" })).toBeNull();
    expect(screen.queryByRole("button", { name: /のメニュー$/ })).toBeNull();
    expect(within(screen.getByText(brokenRule.name).closest("li") as HTMLElement).getByText("無効")).toBeTruthy();
    // 実行の記録は見られる
    expect(screen.getByRole("button", { name: `${cancelRule.name} の実行の記録` })).toBeTruthy();
  });

  it("行ごとの操作は API の rule.canEdit で決め、変えられる行にだけ出す", async () => {
    const rules = ruleRoutes({
      workspaceRules: [{ ...cancelRule, canEdit: false }, { ...brokenRule, canEdit: true }],
    });
    list({ canEdit: true }, { ...rules, GET: { ...catalogRoutes, ...rules.GET } });
    const locked = within((await screen.findByText(cancelRule.name)).closest("li") as HTMLElement);
    expect(locked.queryByRole("switch")).toBeNull();
    expect(locked.queryByRole("button", { name: `${cancelRule.name} を並べ替え` })).toBeNull();
    expect(locked.queryByRole("button", { name: `${cancelRule.name} のメニュー` })).toBeNull();
    const editable = within(screen.getByRole("switch", { name: brokenRule.name }).closest("li") as HTMLElement);
    expect(editable.getByRole("button", { name: `${brokenRule.name} を並べ替え` })).toBeTruthy();
    expect(editable.getByRole("button", { name: `${brokenRule.name} のメニュー` })).toBeTruthy();
  });

  it("ルールが無ければ空の状態を出す", async () => {
    const rules = ruleRoutes({ workspaceRules: [] });
    list({}, { ...rules, GET: { ...catalogRoutes, ...rules.GET } });
    expect(await screen.findByText("ルールはまだありません")).toBeTruthy();
    expect(screen.getByText("ステータスの変化などをきっかけに、担当者やプロパティを自動で変えられます")).toBeTruthy();
  });
});

describe("RunLogDialog", () => {
  it("結果を文で出し、失敗には理由を添え、タスクのキーはタスクへのリンクにする", async () => {
    const onNavigate = vi.fn();
    list({ onNavigate });
    await user().click(await screen.findByRole("button", { name: `${cancelRule.name} の実行の記録` }));
    const dialog = await screen.findByRole("dialog", { name: `${cancelRule.name} の実行の記録` });
    expect(await within(dialog).findByText("変更しました")).toBeTruthy();
    expect(within(dialog).getByText("変更はありませんでした")).toBeTruthy();
    expect(within(dialog).getByText("失敗しました")).toBeTruthy();
    expect(within(dialog).getByText(sampleRuleRuns[0].detail)).toBeTruthy();
    const [link] = within(dialog).getAllByRole("link", { name: sampleRuleRuns[0].taskKey });
    expect(link.getAttribute("href")).toBe(`/w/${ws}/tasks/${sampleRuleRuns[0].taskKey}`);
    await user().click(link);
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/${sampleRuleRuns[0].taskKey}`);
    // 1 ページに満たなければ続きは無い
    expect(within(dialog).queryByRole("button", { name: "さらに表示" })).toBeNull();
  });

  it("「さらに表示」で最後の記録の ID を before に付けて続きを引く", async () => {
    const runs: RuleRun[] = Array.from({ length: 51 }, (_, i) => ({
      ...sampleRuleRuns[2],
      id: `run-${String(100 - i)}`,
      taskKey: `WEB-${i + 1}`,
    }));
    const routes = routesWith(runs);
    const get = spy(routes, "GET", "/api/workspaces/{workspaceId}/rules/{ruleId}/runs");
    list({}, routes);
    await user().click(await screen.findByRole("button", { name: `${cancelRule.name} の実行の記録` }));
    const dialog = await screen.findByRole("dialog");
    expect(await within(dialog).findByRole("link", { name: "WEB-50" })).toBeTruthy();
    expect(within(dialog).queryByRole("link", { name: "WEB-51" })).toBeNull();
    await user().click(within(dialog).getByRole("button", { name: "さらに表示" }));
    expect(await within(dialog).findByRole("link", { name: "WEB-51" })).toBeTruthy();
    expect((get.mock.calls[1][0] as Params).params.query).toEqual(expect.objectContaining({ before: runs[49].id }));
  });
});

describe("ルールの一覧を出す画面", () => {
  it("ワークフロータブにプロジェクトのルールと、ワークスペースのルールが先に動く注記を出す", async () => {
    const onNavigate = vi.fn();
    const routes = projectRoutes();
    setup(<WorkflowTab workspaceId={ws} projectId={pid} onNavigate={onNavigate} />, {
      ...routes,
      GET: { ...catalogRoutes, ...routes.GET },
    });
    expect(screen.getByRole("heading", { name: "このプロジェクトのルール" })).toBeTruthy();
    expect(await screen.findByText(projectRule.name)).toBeTruthy();
    expect(screen.queryByText(cancelRule.name)).toBeNull();
    // オーナー(sampleProject.myRole)は変えられる
    expect(screen.getByRole("switch", { name: projectRule.name })).toBeTruthy();
    const link = screen.getByRole("link", { name: /ワークスペースのルール/ });
    expect(link.getAttribute("href")).toBe(`/w/${ws}/settings/rules`);
  });

  it("参加者のワークフロータブでは変えられない", async () => {
    const routes = projectRoutes({ myRole: "participant" });
    setup(<WorkflowTab workspaceId={ws} projectId={pid} onNavigate={vi.fn()} />, {
      ...routes,
      GET: { ...catalogRoutes, ...routes.GET },
    });
    expect(await screen.findByText(projectRule.name)).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
  });

  it("設定の /settings/rules にワークスペースのルールを出す", async () => {
    const { routes } = settingsRoutes();
    setup(<SettingsLayout workspaceId={ws} section="rules" onNavigate={vi.fn()} />, routes);
    expect(screen.getByRole("link", { name: "ルール" }).getAttribute("aria-current")).toBe("page");
    expect(await screen.findByText(cancelRule.name)).toBeTruthy();
    expect(screen.queryByText(projectRule.name)).toBeNull();
    // admin は変えられる
    expect(await screen.findByRole("switch", { name: cancelRule.name })).toBeTruthy();
  });
});
