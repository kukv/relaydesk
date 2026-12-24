import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError } from "../../api/client";
import type { components } from "../../api/schema.gen";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { clearNotice, useNotice } from "../../app/notice";
import { fakeApi, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { sampleAttachments, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { taskRoutes } from "../../testing/taskRoutes";
import { attachmentMarkdown } from "./attachments";
import { TaskPage } from "./TaskPage";

type Attachment = components["schemas"]["Attachment"];

const ws = sampleWorkspace.id;
const [, task2] = sampleTasks;
const [image, pdf] = sampleAttachments;

const uploadPath = "/api/workspaces/{workspaceId}/tasks/{taskId}/attachments";
const urlPath = "/api/workspaces/{workspaceId}/attachments/{attachmentId}/download-url";
const deletePath = "/api/workspaces/{workspaceId}/attachments/{attachmentId}";

type UploadInit = { body: unknown; bodySerializer: (b: unknown) => unknown };

function spy(routes: FakeRoutes, method: keyof FakeRoutes, path: string) {
  const original = routes[method]?.[path] as FakeRoute;
  const fn = vi.fn(original);
  routes[method] = { ...routes[method], [path]: fn };
  return fn;
}

function NoticeText() {
  return <p data-testid="notice">{useNotice()?.message}</p>;
}

function setup(opts: { body?: string; server?: ReturnType<typeof taskRoutes> } = {}) {
  const server =
    opts.server ?? taskRoutes({ tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: opts.body ?? "" } : t)) });
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={fakeApi(server.routes)} auth={auth}>
        <TaskPage workspaceId={ws} taskKey={task2.key} onNavigate={() => {}} />
        <NoticeText />
      </AppContextProvider>
    </QueryClientProvider>,
  );
  return { server };
}

const user = () => userEvent.setup();
// window.open が返すウィンドウの代わり(開いた先の location・opener・close だけを見る)
function fakeWindow() {
  return { opener: window as unknown, location: { href: "about:blank" }, close: vi.fn() };
}

const notice = () => screen.getByTestId("notice").textContent;

function file(name: string, type: string, size?: number): File {
  const f = new File(["x"], name, { type });
  if (size !== undefined) Object.defineProperty(f, "size", { value: size });
  return f;
}

async function editBody() {
  await screen.findByRole("heading", { level: 1, name: task2.title });
  await user().click(screen.getByRole("button", { name: "本文を編集" }));
  return screen.getByRole("textbox", { name: "本文" }) as HTMLTextAreaElement;
}

function placeCaret(area: HTMLTextAreaElement, index: number) {
  area.focus();
  area.setSelectionRange(index, index);
}

function fileInput(region: HTMLElement): HTMLInputElement {
  const input = region.querySelector<HTMLInputElement>('input[type="file"]');
  if (input === null) throw new Error("file input not found");
  return input;
}

afterEach(() => {
  cleanup();
  clearNotice();
  vi.restoreAllMocks();
});

describe("attachmentMarkdown", () => {
  const base: Attachment = { ...pdf };
  it("画像は ![name](attachment:<ID>)、他は [name](attachment:<ID>)", () => {
    expect(attachmentMarkdown(image)).toBe(`![一覧の画面案.png](attachment:${image.id})`);
    expect(attachmentMarkdown(pdf)).toBe(`[一覧の仕様.pdf](attachment:${pdf.id})`);
  });
  it("パラメータ付きの画像の種類も画像、SVG は画像にしない", () => {
    expect(attachmentMarkdown({ ...base, contentType: "image/webp; charset=binary" })).toMatch(/^!\[/);
    expect(attachmentMarkdown({ ...base, contentType: "image/svg+xml" })).toMatch(/^\[/);
  });
  it("名前の [ ] \\ を逃がす", () => {
    expect(attachmentMarkdown({ ...base, fileName: "a[1]\\b.txt" })).toBe(`[a\\[1\\]\\\\b.txt](attachment:${pdf.id})`);
  });
});

describe("本文への添付", () => {
  it("ファイルを選ぶと POST し(FormData の file)、本文の caret の位置に差し込む", async () => {
    const server = taskRoutes({ tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: "" } : t)) });
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    fireEvent.change(area, { target: { value: "前後" } });
    placeCaret(area, 1);
    fireEvent.change(fileInput(screen.getByRole("region", { name: "本文" })), {
      target: { files: [file("メモ.txt", "text/plain")] },
    });
    await waitFor(() => expect(area.value).toMatch(/^前\[メモ\.txt\]\(attachment:[0-9a-f-]+\)後$/));
    expect(post).toHaveBeenCalledTimes(1);
    const init = post.mock.calls[0][0] as UploadInit;
    const form = init.bodySerializer(init.body) as FormData;
    expect(form).toBeInstanceOf(FormData);
    expect((form.get("file") as File).name).toBe("メモ.txt");
  });

  it("貼り付けた画像を送って ![name](attachment:<ID>) を差し込む。文字の貼り付けは添付にしない", async () => {
    const server = taskRoutes({ tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: "" } : t)) });
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    fireEvent.change(area, { target: { value: "見本: " } });
    placeCaret(area, 4);
    fireEvent.paste(area, { clipboardData: { files: [file("貼り付け.png", "image/png")], types: ["Files"] } });
    await waitFor(() => expect(area.value).toMatch(/^見本: !\[貼り付け\.png\]\(attachment:[0-9a-f-]+\)$/));
    fireEvent.paste(area, { clipboardData: { files: [], types: ["text/plain"] } });
    expect(post).toHaveBeenCalledTimes(1);
  });

  it("ドロップしたファイルを送って差し込む", async () => {
    setup();
    const area = await editBody();
    placeCaret(area, 0);
    fireEvent.drop(area, { dataTransfer: { files: [file("ログ.txt", "text/plain")], types: ["Files"] } });
    await waitFor(() => expect(area.value).toMatch(/^\[ログ\.txt\]\(attachment:[0-9a-f-]+\)$/));
  });

  it("複数のファイルは順に送り、前に差し込んだものの後ろに続けて差し込む", async () => {
    setup();
    const area = await editBody();
    fireEvent.change(area, { target: { value: "前後" } });
    placeCaret(area, 1);
    fireEvent.drop(area, {
      dataTransfer: { files: [file("a.txt", "text/plain"), file("b.txt", "text/plain")], types: ["Files"] },
    });
    await waitFor(() => expect(area.value).toMatch(/^前\[a\.txt\]\(attachment:[0-9a-f-]+\)\[b\.txt\]\(attachment:[0-9a-f-]+\)後$/));
  });

  it("10MB + 1 バイトは送らずに「10MB までのファイルを選んでください」", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    fireEvent.drop(area, {
      dataTransfer: { files: [file("大きい.zip", "application/zip", 10 * 1024 * 1024 + 1)], types: ["Files"] },
    });
    await waitFor(() => expect(notice()).toBe("10MB までのファイルを選んでください"));
    expect(post).not.toHaveBeenCalled();
    expect(area.value).toBe("");
  });

  it("0 バイトのファイルは送らずに日本語の文言を出す", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    fireEvent.drop(area, { dataTransfer: { files: [file("空.txt", "text/plain", 0)], types: ["Files"] } });
    await waitFor(() => expect(notice()).toBe("空のファイルは添付できません。中身のあるファイルを選んでください"));
    expect(post).not.toHaveBeenCalled();
  });

  it("文字とファイルの両方を持つ貼り付けは、送らずに通常の貼り付けにする", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    const notPrevented = fireEvent.paste(area, {
      clipboardData: { files: [file("表.png", "image/png")], types: ["Files", "text/plain"] },
    });
    expect(notPrevented).toBe(true);
    expect(post).not.toHaveBeenCalled();
  });

  it("入力欄の外に落としたファイルはブラウザで開かない(文字のドラッグは止めない)", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    await editBody();
    const files = { files: [file("外.txt", "text/plain")], types: ["Files"] };
    expect(fireEvent.dragOver(document.body, { dataTransfer: files })).toBe(false);
    expect(fireEvent.drop(document.body, { dataTransfer: files })).toBe(false);
    const text = { files: [], types: ["text/plain"] };
    expect(fireEvent.dragOver(document.body, { dataTransfer: text })).toBe(true);
    expect(fireEvent.drop(document.body, { dataTransfer: text })).toBe(true);
    expect(post).not.toHaveBeenCalled();
  });

  it("ちょうど 10MB は送る", async () => {
    const server = taskRoutes();
    const post = spy(server.routes, "POST", uploadPath);
    setup({ server });
    const area = await editBody();
    fireEvent.drop(area, {
      dataTransfer: { files: [file("ちょうど.zip", "application/zip", 10 * 1024 * 1024)], types: ["Files"] },
    });
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
  });

  it("アップロードの失敗(400)はサーバの文言を出し、本文に差し込まない", async () => {
    const server = taskRoutes();
    server.routes.POST![uploadPath] = () => {
      throw new ApiError(400, "validation", "validation failed: file too large");
    };
    setup({ server });
    const area = await editBody();
    fireEvent.drop(area, { dataTransfer: { files: [file("a.txt", "text/plain")], types: ["Files"] } });
    await waitFor(() => expect(notice()).toContain("validation failed: file too large"));
    expect(area.value).toBe("");
  });
});

// サーバは 1 人のアップロードを同時に 1 件しか受けず、混んでいれば 429 で断る
describe("アップロードの混雑", () => {
  it("本文とコメントに続けて添付しても、前のものを送り終えてから次を送る", async () => {
    const server = taskRoutes();
    const ok = server.routes.POST![uploadPath];
    const finish: (() => void)[] = [];
    const post = vi.fn<FakeRoute>(async (init) => {
      await new Promise<void>((resolve) => finish.push(resolve));
      return ok(init);
    });
    server.routes.POST![uploadPath] = post;
    setup({ server });
    const body = await editBody();
    const comment = screen.getByRole("textbox", { name: "コメント" }) as HTMLTextAreaElement;
    fireEvent.drop(body, { dataTransfer: { files: [file("a.txt", "text/plain")], types: ["Files"] } });
    fireEvent.drop(comment, { dataTransfer: { files: [file("b.txt", "text/plain")], types: ["Files"] } });
    await waitFor(() => expect(post).toHaveBeenCalledTimes(1));
    finish[0]();
    await waitFor(() => expect(body.value).toContain("[a.txt]"));
    await waitFor(() => expect(post).toHaveBeenCalledTimes(2));
    finish[1]();
    await waitFor(() => expect(comment.value).toContain("[b.txt]"));
  });

  it("429 なら待って送り直し、通知を出さない", async () => {
    const server = taskRoutes();
    const ok = server.routes.POST![uploadPath];
    const post = vi.fn<FakeRoute>((init) => {
      if (post.mock.calls.length === 1) throw new ApiError(429, "internal", "Too Many Requests");
      return ok(init);
    });
    server.routes.POST![uploadPath] = post;
    setup({ server });
    const area = await editBody();
    fireEvent.drop(area, { dataTransfer: { files: [file("a.txt", "text/plain")], types: ["Files"] } });
    await waitFor(() => expect(area.value).toContain("[a.txt]"), { timeout: 3000 });
    expect(post).toHaveBeenCalledTimes(2);
    expect(notice()).toBe("");
  });
});

describe("コメントへの添付", () => {
  it("コメントの入力欄に貼り付けると送って caret の位置に差し込む", async () => {
    setup();
    await screen.findByRole("heading", { level: 1, name: task2.title });
    const area = screen.getByRole("textbox", { name: "コメント" }) as HTMLTextAreaElement;
    fireEvent.change(area, { target: { value: "これ" } });
    placeCaret(area, 2);
    fireEvent.paste(area, { clipboardData: { files: [file("画面.png", "image/png")], types: ["Files"] } });
    await waitFor(() => expect(area.value).toMatch(/^これ!\[画面\.png\]\(attachment:[0-9a-f-]+\)$/));
  });

  it("「ファイルを添付」でファイルを選べる", async () => {
    setup();
    await screen.findByRole("heading", { level: 1, name: task2.title });
    const region = screen.getByRole("region", { name: "コメント入力" });
    expect(within(region).getByRole("button", { name: "ファイルを添付" })).toBeTruthy();
    fireEvent.change(fileInput(region), { target: { files: [file("b.txt", "text/plain")] } });
    const area = within(region).getByRole("textbox", { name: "コメント" }) as HTMLTextAreaElement;
    await waitFor(() => expect(area.value).toMatch(/^\[b\.txt\]\(attachment:/));
  });
});

describe("attachment: の表示", () => {
  it("画像は download-url を取って <img> で描く", async () => {
    const server = taskRoutes({
      tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: attachmentMarkdown(image) } : t)),
    });
    const getUrl = spy(server.routes, "GET", urlPath);
    setup({ server });
    const body = await screen.findByRole("region", { name: "本文" });
    const img = (await within(body).findByRole("img", { name: image.fileName })) as HTMLImageElement;
    expect(img.src).toBe(`https://files.example.test/${image.id}`);
    expect(getUrl).toHaveBeenCalledTimes(1);
  });

  it("画像以外はクリックしてから download-url を取って開く", async () => {
    const server = taskRoutes({
      tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: `仕様は ${attachmentMarkdown(pdf)} を見る` } : t)),
    });
    const getUrl = spy(server.routes, "GET", urlPath);
    const win = fakeWindow();
    const open = vi.spyOn(window, "open").mockReturnValue(win as unknown as Window);
    setup({ server });
    const body = await screen.findByRole("region", { name: "本文" });
    const link = await within(body).findByRole("button", { name: pdf.fileName });
    expect(getUrl).not.toHaveBeenCalled();
    // ポップアップとして止められないよう、URL を待たずにクリックの時点で空のウィンドウを開く
    fireEvent.click(link);
    expect(open).toHaveBeenCalledWith("about:blank", "_blank");
    expect(win.opener).toBeNull();
    await waitFor(() => expect(win.location.href).toBe(`https://files.example.test/${pdf.id}`));
    expect(open).toHaveBeenCalledTimes(1);
    expect(getUrl).toHaveBeenCalledTimes(1);
    expect(win.close).not.toHaveBeenCalled();
  });

  it("消された添付を開こうとすると通知する", async () => {
    const server = taskRoutes({
      attachments: [],
      tasks: sampleTasks.map((t) => (t.id === task2.id ? { ...t, body: attachmentMarkdown(pdf) } : t)),
    });
    const win = fakeWindow();
    vi.spyOn(window, "open").mockReturnValue(win as unknown as Window);
    setup({ server });
    const body = await screen.findByRole("region", { name: "本文" });
    await user().click(await within(body).findByRole("button", { name: pdf.fileName }));
    await waitFor(() => expect(notice()).toBe("この添付は削除されたか、見られなくなりました"));
    // 先に開いた空のウィンドウは閉じる
    expect(win.close).toHaveBeenCalledTimes(1);
    expect(win.location.href).toBe("about:blank");
  });
});

describe("添付の一覧", () => {
  it("本文の下・子タスクの前に、名前と大きさを並べる", async () => {
    setup();
    const list = await screen.findByRole("list", { name: "添付" });
    const order = [
      screen.getByRole("region", { name: "本文" }),
      screen.getByRole("heading", { name: "添付" }),
      screen.getByRole("heading", { name: "子タスク" }),
    ];
    for (let i = 1; i < order.length; i++) {
      expect(order[i - 1].compareDocumentPosition(order[i]) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    }
    const items = within(list).getAllByRole("listitem");
    expect(items).toHaveLength(2);
    expect(items[0].textContent).toContain(image.fileName);
    expect(items[0].textContent).toContain("240 KB");
    expect(items[1].textContent).toContain("1.2 MB");
  });

  it("確認してから削除する。キャンセルでは消さない", async () => {
    const server = taskRoutes();
    const del = spy(server.routes, "DELETE", deletePath);
    setup({ server });
    const list = await screen.findByRole("list", { name: "添付" });
    await user().click(within(list).getByRole("button", { name: `${pdf.fileName} を削除` }));
    await user().click(await screen.findByRole("button", { name: "キャンセル" }));
    expect(del).not.toHaveBeenCalled();

    await user().click(within(list).getByRole("button", { name: `${pdf.fileName} を削除` }));
    const dialog = await screen.findByRole("dialog", { name: "添付を削除しますか" });
    await user().click(within(dialog).getByRole("button", { name: "削除する" }));
    await waitFor(() => expect(within(list).getAllByRole("listitem")).toHaveLength(1));
    expect(del).toHaveBeenCalledTimes(1);
    expect((del.mock.calls[0][0] as { params: { path: { attachmentId: string } } }).params.path.attachmentId).toBe(pdf.id);
  });

  it("viewer には削除と添付の操作を出さない", async () => {
    setup({ server: taskRoutes({ myRole: "viewer" }) });
    const list = await screen.findByRole("list", { name: "添付" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
    expect(within(list).queryByRole("button", { name: /を削除$/ })).toBeNull();
    expect(screen.queryByRole("button", { name: "ファイルを添付" })).toBeNull();
  });

  it("一覧を取れなければ、することの分かる文と再試行を出し、再試行で取り直す", async () => {
    const server = taskRoutes();
    const listPath = "/api/workspaces/{workspaceId}/tasks/{taskId}/attachments";
    const ok = server.routes.GET![listPath];
    let fail = true;
    server.routes.GET![listPath] = (init) => {
      if (fail) throw new ApiError(500, "internal", "internal error");
      return ok(init);
    };
    setup({ server });
    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("添付を読み込めませんでした");
    fail = false;
    await user().click(within(alert).getByRole("button", { name: "再試行" }));
    const list = await screen.findByRole("list", { name: "添付" });
    expect(within(list).getAllByRole("listitem")).toHaveLength(2);
  });

  it("添付が無ければ一覧ごと出さない", async () => {
    setup({ server: taskRoutes({ attachments: [] }) });
    await screen.findByRole("heading", { level: 1, name: task2.title });
    await screen.findByRole("heading", { name: "子タスク" });
    expect(screen.queryByRole("heading", { name: "添付" })).toBeNull();
  });
});
