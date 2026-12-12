import type { Api } from "../api/client";

export type FakeRoute = (init: unknown) => Promise<unknown> | unknown;

type Method = "GET" | "POST" | "PUT" | "PATCH" | "DELETE";

export type FakeRoutes = Partial<Record<Method, Record<string, FakeRoute>>>;

const methods: Method[] = ["GET", "POST", "PUT", "PATCH", "DELETE"];

/** 解決しない Promise を返す。読み込み中の Story 用。 */
export const pendingRoute: FakeRoute = () => new Promise(() => {});

/** reject する。失敗の Story 用。 */
export const failingRoute: FakeRoute = () => Promise.reject(new Error("network"));

export function fakeApi(routes: FakeRoutes): Api {
  const api: Record<string, (path: string, init?: unknown) => Promise<unknown>> = {};
  for (const method of methods) {
    api[method] = async (path, init) => {
      const route = routes[method]?.[path];
      if (route === undefined) {
        throw new Error(`fakeApi: ${method} ${path} is not defined`);
      }
      return route(init);
    };
  }
  return api as unknown as Api;
}
