import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { createWorkspaceEvents, nextRetryDelay, type WorkspaceEvent } from "./workspaceEvents";

function sse(body: string, status = 200): Response {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      controller.enqueue(new TextEncoder().encode(body));
      controller.close();
    },
  });
  return new Response(status === 200 ? stream : null, {
    status,
    headers: { "Content-Type": "text/event-stream" },
  });
}

function setup(responses: Response[], tokens: (string | null)[] = ["t1", "t2", "t3"]) {
  const fetchImpl = vi.fn<typeof fetch>(async () => {
    const next = responses.shift();
    if (!next) throw new Error("unexpected fetch");
    return next;
  });
  const getToken = vi.fn(async () => tokens.shift() ?? null);
  const onUnauthorized = vi.fn();
  const onEvent = vi.fn<(e: WorkspaceEvent) => void>();
  const onReconnect = vi.fn();
  const onGone = vi.fn();
  const connect = createWorkspaceEvents(
    getToken,
    onUnauthorized,
    fetchImpl as unknown as typeof fetch,
  );
  // 3 つのハンドラをまとめて渡すための値
  const handlers = { onEvent, onReconnect, onGone };
  return { fetchImpl, onUnauthorized, onEvent, onReconnect, onGone, handlers, connect };
}

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
});

describe("createWorkspaceEvents", () => {
  it("イベントを解釈して onEvent に渡し、未知のイベントは無視する", async () => {
    const s = setup([
      sse(
        'event: task.changed\ndata: {"taskId":"t1","projectId":"p1"}\n\n' +
          "event: unknown.thing\ndata: {}\n\n" +
          'event: task.removed\ndata: {"taskId":"t2","projectId":"p1"}\n\n' +
          'event: project.changed\ndata: {"projectId":"p2"}\n\n' +
          'event: comment.changed\ndata: {"taskId":"t3","projectId":"p1","commentId":"c1"}\n\n' +
          'event: agent_run.changed\ndata: {"taskId":"t4","projectId":"p1","runId":"r1"}\n\n' +
          "event: notification.changed\ndata: {}\n\n" +
          "event: membership.revoked\ndata: {}\n\n",
      ),
    ]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    disconnect();
    expect(s.onEvent.mock.calls.map((c) => c[0])).toEqual([
      { type: "task.changed", taskId: "t1", projectId: "p1" },
      { type: "task.removed", taskId: "t2", projectId: "p1" },
      { type: "project.changed", projectId: "p2" },
      { type: "comment.changed", taskId: "t3", projectId: "p1", commentId: "c1" },
      { type: "agent_run.changed", taskId: "t4", projectId: "p1", runId: "r1" },
      { type: "notification.changed" },
      { type: "membership.revoked" },
    ]);
    expect(s.onReconnect).not.toHaveBeenCalled();
  });

  it("接続のたびに新しいトークンを付ける", async () => {
    const s = setup([sse(""), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    await vi.advanceTimersByTimeAsync(1000);
    disconnect();
    const auths = s.fetchImpl.mock.calls.map((c) =>
      new Headers(c[1]?.headers).get("Authorization"),
    );
    expect(auths).toEqual(["Bearer t1", "Bearer t2"]);
    expect(String(s.fetchImpl.mock.calls[0][0])).toBe(
      `${window.location.origin}/api/workspaces/w1/events`,
    );
  });

  it("サーバが閉じたら 1 秒後に再接続し、2 回目の成功で onReconnect を 1 回呼ぶ", async () => {
    const s = setup([sse(""), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
    expect(s.onReconnect).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(999);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(s.fetchImpl).toHaveBeenCalledTimes(2);
    expect(s.onReconnect).toHaveBeenCalledTimes(1);
    disconnect();
  });

  it("401 は onUnauthorized を呼んで再試行しない", async () => {
    const s = setup([sse("", 401), sse("")]);
    s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(s.onUnauthorized).toHaveBeenCalledTimes(1);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
  });

  it("404 は onGone を 1 回呼んで再試行しない", async () => {
    const s = setup([sse("", 404), sse("")]);
    s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(s.onGone).toHaveBeenCalledTimes(1);
    expect(s.onUnauthorized).not.toHaveBeenCalled();
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
  });

  it("403 は onGone を 1 回呼んで再試行しない", async () => {
    const s = setup([sse("", 403), sse("")]);
    s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(s.onGone).toHaveBeenCalledTimes(1);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
  });

  it("401 とその他の 4xx では onGone を呼ばない", async () => {
    for (const status of [401, 400]) {
      const s = setup([sse("", status), sse("")]);
      s.connect("w1", s.handlers);
      await vi.advanceTimersByTimeAsync(60_000);
      expect(s.onGone).not.toHaveBeenCalled();
      expect(s.fetchImpl).toHaveBeenCalledTimes(1);
    }
  });

  // 購読の上限(429)は、ほかの接続が閉じれば空くので、止めずに、待ち時間を延ばしながら再試行する。onGone は呼ばない。
  it("429 は止めずに、1 秒、2 秒と待ち時間を延ばして再試行する", async () => {
    const s = setup([sse("", 429), sse("", 429), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(2);
    await vi.advanceTimersByTimeAsync(1000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(2);
    expect(s.onReconnect).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(3);
    // 待っている間の変更は届いていないので、初めてつながったときも取り直させる
    expect(s.onReconnect).toHaveBeenCalledTimes(1);
    expect(s.onGone).not.toHaveBeenCalled();
    expect(s.onUnauthorized).not.toHaveBeenCalled();
    disconnect();
  });

  it("503 は 1 秒後に再試行する", async () => {
    const s = setup([sse("", 503), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(1000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(2);
    expect(s.onUnauthorized).not.toHaveBeenCalled();
    disconnect();
  });

  it("2xx でも event-stream でなければ再試行する", async () => {
    const s = setup([new Response("<html>", { status: 200 }), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(1000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(2);
    disconnect();
  });

  it("disconnect でリクエストを中断し、以後再接続しない", async () => {
    const s = setup([sse(""), sse("")]);
    const disconnect = s.connect("w1", s.handlers);
    await vi.advanceTimersByTimeAsync(0);
    const signal = s.fetchImpl.mock.calls[0][1]?.signal;
    expect(signal?.aborted).toBe(false);
    disconnect();
    expect(signal?.aborted).toBe(true);
    await vi.advanceTimersByTimeAsync(60_000);
    expect(s.fetchImpl).toHaveBeenCalledTimes(1);
  });
});

describe("nextRetryDelay", () => {
  it("1 秒から倍々で上限 30 秒", () => {
    expect(nextRetryDelay(null)).toBe(1000);
    expect(nextRetryDelay(1000)).toBe(2000);
    expect(nextRetryDelay(16000)).toBe(30000);
    expect(nextRetryDelay(30000)).toBe(30000);
  });
});
