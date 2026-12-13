import { QueryClient } from "@tanstack/react-query";
import { RouterProvider, createMemoryHistory } from "@tanstack/react-router";
import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppProviders } from "./AppProviders";
import type { Auth } from "./auth";
import { createServices } from "./createServices";
import { createAppRouter } from "./router";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

describe("createServices", () => {
  it("API が 403 account_disabled を返すと、起動時でも /disabled の案内を出す", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockImplementation(() =>
        Promise.resolve(
          new Response(JSON.stringify({ code: "account_disabled", message: "disabled" }), {
            status: 403,
            headers: { "Content-Type": "application/json" },
          }),
        ),
      ),
    );
    const auth = {
      getToken: vi.fn().mockResolvedValue("t"),
      removeUser: vi.fn().mockResolvedValue(undefined),
    } as unknown as Auth;
    const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const router = createAppRouter(createMemoryHistory({ initialEntries: ["/"] }));
    const { api, events } = createServices(auth, queryClient, router);

    render(
      <AppProviders api={api} auth={auth} events={events} queryClient={queryClient}>
        <RouterProvider router={router} />
      </AppProviders>,
    );

    expect(await screen.findByText("このアカウントは無効です。管理者に連絡してください")).toBeTruthy();
    expect(router.state.location.pathname).toBe("/disabled");
    expect(auth.removeUser).not.toHaveBeenCalled();
  });
});
