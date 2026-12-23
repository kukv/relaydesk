import type { Page, Request } from "@playwright/test";

// ページのイベントの購読(SSE)の接続を追う。
// サーバは購読を開いてから 200 のヘッダを返す(events_handler.go)ので、200 を返して終わっていない接続があれば以降の変更は届く。
// 読み直しで切れた接続は requestfailed、サーバが閉じた接続は requestfinished で、今の接続から外す。
// opened は 200 を受けた回数。クライアントは再接続のとき全クエリを取り直すので、確かめる間に増えていないことも見る。
export type EventStreams = { live: Set<Request>; opened: number };

export function trackEventStreams(page: Page): EventStreams {
  const streams: EventStreams = { live: new Set(), opened: 0 };
  page.on("response", (res) => {
    if (res.status() === 200 && new URL(res.url()).pathname.endsWith("/events")) {
      streams.live.add(res.request());
      streams.opened++;
    }
  });
  page.on("requestfinished", (req) => streams.live.delete(req));
  page.on("requestfailed", (req) => streams.live.delete(req));
  return streams;
}

// 開いているワークスペースのイベントを、今のページが購読しているか。
export function subscribed(page: Page, streams: EventStreams): boolean {
  const workspaceId = new URL(page.url()).pathname.split("/")[2];
  return [...streams.live].some((r) => new URL(r.url()).pathname === `/api/workspaces/${workspaceId}/events`);
}
