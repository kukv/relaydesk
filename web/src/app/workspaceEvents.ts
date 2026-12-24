import { fetchEventSource } from "@microsoft/fetch-event-source";
import type { components } from "../api/schema.gen";

type TaskEventData = components["schemas"]["TaskEventData"];
type ProjectEventData = components["schemas"]["ProjectEventData"];
type CommentEventData = components["schemas"]["CommentEventData"];
type AgentRunEventData = components["schemas"]["AgentRunEventData"];

/** ワークスペースの SSE のイベント。何が変わったかの ID だけを運ぶので、受けたら取り直す。 */
export type WorkspaceEvent =
  | { type: "task.changed" | "task.removed"; taskId: string; projectId: string }
  | { type: "project.changed"; projectId: string }
  | { type: "comment.changed"; taskId: string; projectId: string; commentId: string }
  | { type: "agent_run.changed"; taskId: string; projectId: string; runId: string }
  | { type: "membership.revoked" }
  | { type: "notification.changed" };

export type WorkspaceEventHandlers = {
  onEvent: (e: WorkspaceEvent) => void;
  onReconnect: () => void;
  /** 接続時に 403/404 でワークスペースの外にいると分かったとき(revoked を取りこぼした場合など)。 */
  onGone: () => void;
};

/** ワークスペースのイベントを購読する。戻り値の関数で切断する。 */
export type ConnectWorkspaceEvents = (
  workspaceId: string,
  handlers: WorkspaceEventHandlers,
) => () => void;

const initialDelayMs = 1000;
const maxDelayMs = 30000;

/** 再接続までの待ち時間。1 秒から倍々で、上限は 30 秒。 */
export function nextRetryDelay(previous: number | null): number {
  if (previous === null) return initialDelayMs;
  return Math.min(previous * 2, maxDelayMs);
}

/** 再試行せずに止めるためのエラー。 */
class StopError extends Error {}
/** サーバが正常に閉じたあと、再接続させるためのエラー。 */
class RetryError extends Error {}

// 知らないイベント名は null(サーバが種類を足しても画面を壊さない)。
function parseEvent(name: string, data: string): WorkspaceEvent | null {
  switch (name) {
    case "task.changed":
    case "task.removed": {
      const { taskId, projectId } = JSON.parse(data) as TaskEventData;
      return { type: name, taskId, projectId };
    }
    case "project.changed": {
      const { projectId } = JSON.parse(data) as ProjectEventData;
      return { type: name, projectId };
    }
    case "comment.changed": {
      const { taskId, projectId, commentId } = JSON.parse(data) as CommentEventData;
      return { type: name, taskId, projectId, commentId };
    }
    case "agent_run.changed": {
      const { taskId, projectId, runId } = JSON.parse(data) as AgentRunEventData;
      return { type: name, taskId, projectId, runId };
    }
    case "membership.revoked":
    case "notification.changed":
      return { type: name };
    default:
      return null;
  }
}

export function createWorkspaceEvents(
  getToken: () => Promise<string | null>,
  onUnauthorized: () => void,
  fetchImpl: typeof fetch = (...args) => fetch(...args),
): ConnectWorkspaceEvents {
  return (workspaceId, handlers) => {
    const controller = new AbortController();
    const url = `${window.location.origin}/api/workspaces/${workspaceId}/events`;
    let delay: number | null = null;
    let connectedBefore = false;

    // ライブラリは headers を最初の 1 回しか評価しないので、毎回ここでトークンを付ける
    const fetchWithToken: typeof fetch = async (input, init) => {
      const token = await getToken();
      const headers = new Headers(init?.headers);
      if (token !== null) headers.set("Authorization", `Bearer ${token}`);
      return fetchImpl(input, { ...init, headers });
    };

    fetchEventSource(url, {
      openWhenHidden: true,
      fetch: fetchWithToken,
      signal: controller.signal,
      async onopen(res) {
        if (res.status === 401) {
          onUnauthorized();
          throw new StopError("unauthorized");
        }
        // 403/404 はワークスペースの外にいる。membership.revoked を取りこぼしたときもここに来るので知らせてから止める
        if (res.status === 403 || res.status === 404) {
          handlers.onGone();
          throw new StopError(`status ${res.status}`);
        }
        // 429 は購読の上限。ほかの接続が閉じれば空くので、止めずに待ち時間を延ばして再試行する。
        // それ以外の 4xx は止める。5xx(デプロイ中のプロキシの 502/503 など)や想定外の応答は一時的な失敗として再試行する
        if (res.status >= 400 && res.status < 500 && res.status !== 429) {
          throw new StopError(`status ${res.status}`);
        }
        if (!res.ok) throw new Error(`status ${res.status}`);
        if (!res.headers.get("content-type")?.includes("text/event-stream")) {
          throw new Error("unexpected content-type");
        }
        // 初めてつながったときも、失敗を挟んでいれば(delay が残っている)、待つ間の変更を取りこぼしている
        if (connectedBefore || delay !== null) handlers.onReconnect();
        delay = null;
        connectedBefore = true;
      },
      onmessage(msg) {
        const event = parseEvent(msg.event, msg.data);
        if (event !== null) handlers.onEvent(event);
      },
      // サーバが正常に閉じるとライブラリは再接続しないので、投げて onerror 経由で再試行させる
      onclose() {
        throw new RetryError("closed");
      },
      onerror(err) {
        if (err instanceof StopError) throw err;
        delay = nextRetryDelay(delay);
        return delay;
      },
    }).catch(() => {
      // 止める用のエラーは、ここで握りつぶす(状態は呼び出し側に通知済み)
    });

    return () => controller.abort();
  };
}

export const noopEvents: ConnectWorkspaceEvents = () => () => {};
