import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi, type FakeRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { sampleUsage, usageRoute } from "../../testing/usageRoute";
import { UsageSection } from "./UsageSection";

const ws = sampleWorkspace.id;

function setup(route: FakeRoute = usageRoute) {
  const get = vi.fn(route);
  const onNavigate = vi.fn();
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi({ GET: { "/api/workspaces/{workspaceId}/agent-usage": get } })} auth={auth}>
        <UsageSection workspaceId={ws} onNavigate={onNavigate} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { get, onNavigate };
}

const rows = (name: string) =>
  within(screen.getByRole("region", { name }))
    .getAllByRole("row")
    .slice(1)
    .map((r) => r.textContent);

const button = (name: string) => screen.getByRole("button", { name }) as HTMLButtonElement;

afterEach(cleanup);

describe("UsageSection", () => {
  it("今月の合計を予算と割合つきで出し、エージェントとタスクの内訳を出す", async () => {
    setup();
    expect(await screen.findByText("1,234,567 / 20,000,000 トークン(6%)")).toBeTruthy();
    expect(screen.getByText("2026年12月")).toBeTruthy();
    expect(rows("エージェントごと")).toEqual([
      "AIClaude900,00012 回",
      "AIReviewer300,0008 回",
      "削除したエージェント34,5671 回",
    ]);
    expect(rows("タスクごと")).toEqual(["RD-11上限の判定を直す1,193,56718 回", "その他41,0003 回"]);
  });

  it("タスクの行からタスクを開く", async () => {
    const { onNavigate } = setup();
    await userEvent.click(await screen.findByRole("link", { name: "RD-11 上限の判定を直す" }));
    expect(onNavigate).toHaveBeenCalledWith(`/w/${ws}/tasks/RD-11`);
  });

  it("その他が無ければ行を出さない", async () => {
    setup(() => ({ data: { ...sampleUsage, otherTasks: { tokens: 0, runs: 0 } } }));
    await screen.findByText("2026年12月");
    expect(rows("タスクごと")).toHaveLength(1);
  });

  it("前の月へ移るとその月を取り、予算を出さない。今月より先へは進めない", async () => {
    const { get } = setup();
    await screen.findByText("2026年12月");
    expect(button("次の月").disabled).toBe(true);
    await userEvent.click(button("前の月"));
    expect(await screen.findByText("500 トークン")).toBeTruthy();
    expect(screen.getByText("2026年11月")).toBeTruthy();
    expect(get).toHaveBeenLastCalledWith({ params: { path: { workspaceId: ws }, query: { month: "2026-11" } } });
    await userEvent.click(button("次の月"));
    expect(await screen.findByText("1,234,567 / 20,000,000 トークン(6%)")).toBeTruthy();
    expect(button("次の月").disabled).toBe(true);
  });

  it("使っていない月は空の表示にし、月は切り替えられる", async () => {
    setup();
    await screen.findByText("2026年12月");
    await userEvent.click(button("前の月"));
    await userEvent.click(button("前の月"));
    expect(await screen.findByText("この月に使ったトークンはありません")).toBeTruthy();
    expect(screen.queryByRole("table")).toBeNull();
    expect(button("前の月").disabled).toBe(false);
  });

  it("読み込めなければ再試行できる", async () => {
    let fail = true;
    setup((init) => {
      if (fail) throw new Error("network");
      return usageRoute(init);
    });
    expect(await screen.findByText("使用量を読み込めませんでした")).toBeTruthy();
    fail = false;
    await userEvent.click(screen.getByRole("button", { name: /再/ }));
    expect(await screen.findByText("2026年12月")).toBeTruthy();
  });
});
