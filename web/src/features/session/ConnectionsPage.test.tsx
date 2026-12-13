import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import { AppContextProvider } from "../../app/AppProviders";
import type { Auth } from "../../app/auth";
import { clearNotice } from "../../app/notice";
import { fakeApi, type FakeRoutes } from "../../testing/fakeApi";
import { dateTimeText } from "../tasks/dates";
import { ConnectionsPage } from "./ConnectionsPage";

const listPath = "/api/me/oauth-connections";
const itemPath = "/api/me/oauth-connections/{connectionId}";

const connections = [
  { id: "c1", clientName: "Claude Code", connectedAt: "2026-12-10T09:00:00Z", lastUsedAt: "2026-12-12T10:30:00Z" },
  { id: "c2", clientName: "Codex", connectedAt: "2026-12-11T09:00:00Z" },
];

function setup(routes: FakeRoutes) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const invalidate = vi.spyOn(client, "invalidateQueries");
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(routes)} auth={auth}>
        <ConnectionsPage onBack={() => {}} />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { invalidate };
}

afterEach(() => {
  cleanup();
  clearNotice();
});

describe("ConnectionsPage", () => {
  it("404(MCP が無効)なら、汎用のエラーでなく MCP が有効でないことを出す", async () => {
    setup({
      GET: {
        [listPath]: () => {
          throw new ApiError(404, "not_found", "not found");
        },
      },
    });
    expect(await screen.findByText("この relaydesk では MCP は有効になっていません")).toBeTruthy();
    expect(screen.queryByText("接続中のアプリを読み込めませんでした")).toBeNull();
  });

  it("名前・接続した日時・最後に使った日時を並べる(未使用は未使用と出す)", async () => {
    setup({ GET: { [listPath]: () => ({ data: connections }) } });
    const rows = await screen.findAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(within(rows[0]).getByText("Claude Code")).toBeTruthy();
    expect(within(rows[0]).getByText(`接続 ${dateTimeText(connections[0].connectedAt)}`)).toBeTruthy();
    expect(within(rows[0]).getByText(`最後に使った日時 ${dateTimeText(connections[0].lastUsedAt ?? "")}`)).toBeTruthy();
    expect(within(rows[1]).getByText("最後に使った日時 まだ使われていません")).toBeTruthy();
  });

  it("切断は確認のダイアログを経て delete を呼び、一覧を取り直す", async () => {
    const del = vi.fn(() => ({ data: undefined }));
    const { invalidate } = setup({
      GET: { [listPath]: () => ({ data: connections }) },
      DELETE: { [itemPath]: del },
    });
    await userEvent.click(await screen.findByRole("button", { name: "Claude Code を切断" }));
    expect(del).not.toHaveBeenCalled();
    const dialog = await screen.findByRole("dialog");
    await userEvent.click(within(dialog).getByRole("button", { name: "切断する" }));
    await vi.waitFor(() => expect(del).toHaveBeenCalledTimes(1));
    expect(del).toHaveBeenCalledWith(expect.objectContaining({ params: { path: { connectionId: "c1" } } }));
    await vi.waitFor(() => expect(invalidate).toHaveBeenCalledWith({ queryKey: ["oauth-connections"] }));
  });

  it("キャンセルすると切断しない", async () => {
    const del = vi.fn();
    setup({ GET: { [listPath]: () => ({ data: connections }) }, DELETE: { [itemPath]: del } });
    await userEvent.click(await screen.findByRole("button", { name: "Codex を切断" }));
    await userEvent.click(within(await screen.findByRole("dialog")).getByRole("button", { name: "キャンセル" }));
    expect(del).not.toHaveBeenCalled();
  });

  it("接続が無ければ空の状態を出す", async () => {
    setup({ GET: { [listPath]: () => ({ data: [] }) } });
    expect(await screen.findByText("接続中のアプリはありません")).toBeTruthy();
  });
});
