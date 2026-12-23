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
      // 本物の client と同じく response も返す。ヘッダを返すルートは response を自分で渡す。
      return { response: new Response(), ...((await route(init)) as object) };
    };
  }
  return api as unknown as Api;
}
