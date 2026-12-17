import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { cleanup, render, screen, within } from "@testing-library/react";
import type { ReactNode } from "react";
import { afterEach, describe, expect, it } from "vitest";
import type { Auth } from "../../app/auth";
import { AppContextProvider } from "../../app/AppProviders";
import { fakeApi } from "../../testing/fakeApi";
import { sampleMembers, sampleTeams, sampleWorkspace } from "../../testing/samples";
import { Markdown } from "./markdown";

const ws = sampleWorkspace.id;
const [hanako] = sampleMembers;
const [frontend] = sampleTeams;

function renderMarkdown(ui: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  const auth = { getToken: () => Promise.resolve("t") } as unknown as Auth;
  const api = fakeApi({
    GET: {
      "/api/workspaces/{workspaceId}/members": () => ({ data: sampleMembers }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: sampleTeams }),
    },
  });
  return render(
    <QueryClientProvider client={client}>
      <AppContextProvider api={api} auth={auth}>
        {ui}
      </AppContextProvider>
    </QueryClientProvider>,
  );
}

afterEach(cleanup);

describe("Markdown", () => {
  it("生の HTML は要素にしない(<script> を書いても script 要素にならない)", () => {
    const { container } = renderMarkdown(
      <Markdown workspaceId={ws} source={'前<script>alert("x")</script>後\n\n<b>太字</b>'} />,
    );
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("b")).toBeNull();
  });

  it("メンションのトークンを名前のチップにする。分からない相手は「不明な相手」", async () => {
    renderMarkdown(
      <Markdown
        workspaceId={ws}
        source={`<@user:${hanako.principal.id}> と <@team:${frontend.id}> と <@agent:00000000-0000-4000-8000-00000000ffff> へ`}
      />,
    );
    expect(await screen.findByText("@佐藤 花子")).toBeTruthy();
    expect(await screen.findByText("@フロントエンド")).toBeTruthy();
    expect(screen.getByText("@不明な相手")).toBeTruthy();
    expect(screen.queryByText(/<@user:/)).toBeNull();
  });

  it("コードの中のトークンはチップにしない", async () => {
    renderMarkdown(<Markdown workspaceId={ws} source={`\`<@user:${hanako.principal.id}>\``} />);
    expect(await screen.findByText(`<@user:${hanako.principal.id}>`)).toBeTruthy();
  });

  // サーバの escapeMarkdown が打ち消したタイトル(着手しなかったコメントの「- 」と、分け方の提案の「1. 」)
  it.each(["- ", "1. "])("打ち消したトークンは文字のまま、同じ相手への本物のメンションはチップで出す(%s)", async (marker) => {
    const token = `<@user:${hanako.principal.id}>`;
    const escaped = token.replace(/[!-/:-@[-`{-~]/g, "\\$&");
    renderMarkdown(<Markdown workspaceId={ws} source={`${token} 確認\n\n${marker}${escaped} と ${token} へ`} />);
    expect(await screen.findAllByText(`@${hanako.displayName}`)).toHaveLength(2);
    expect(screen.getByRole("listitem").textContent).toBe(`${token} と @${hanako.displayName} へ`);
  });

  it("表とチェックリストを描ける", () => {
    renderMarkdown(
      <Markdown
        workspaceId={ws}
        source={"| 項目 | 値 |\n| --- | --- |\n| 見積もり | 5 |\n\n- [x] 済み\n- [ ] まだ"}
      />,
    );
    const table = screen.getByRole("table");
    expect(within(table).getByRole("columnheader", { name: "項目" })).toBeTruthy();
    expect(within(table).getByRole("cell", { name: "5" })).toBeTruthy();
    const boxes = screen.getAllByRole("checkbox") as HTMLInputElement[];
    expect(boxes.map((b) => b.checked)).toEqual([true, false]);
  });

  it("添付でない画像は読み込まず、リンクにする(見た人のブラウザが外の URL を読みに行かない)", () => {
    const { container } = renderMarkdown(
      <Markdown
        workspaceId={ws}
        source={"![図](https://example.com/a.png?d=1)\n\n![](https://example.com/b.png)\n\n![x](javascript:alert(1))"}
      />,
    );
    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByRole("link", { name: "図" }).getAttribute("href")).toBe("https://example.com/a.png?d=1");
    expect(screen.getByRole("link", { name: "https://example.com/b.png" }).getAttribute("href")).toBe(
      "https://example.com/b.png",
    );
    expect(screen.getByText("x").closest("a")).toBeNull();
  });

  it("リンクの中の画像は文字だけにして、リンクの中にリンクを作らない", () => {
    const { container } = renderMarkdown(
      <Markdown workspaceId={ws} source={"[![badge](https://example.com/b.svg)](https://example.com/ci)"} />,
    );
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector("a a")).toBeNull();
    expect(screen.getByRole("link", { name: "badge" }).getAttribute("href")).toBe("https://example.com/ci");
  });

  it("attachment: のリンクと画像は差し込んだ部品に ID を渡す。既定ではファイル名だけを出す", () => {
    const { container, rerender } = renderMarkdown(
      <Markdown workspaceId={ws} source={"[仕様.pdf](attachment:a1) と ![画面](attachment:a2)"} />,
    );
    expect(screen.getByText("仕様.pdf")).toBeTruthy();
    expect(screen.getByText("画面")).toBeTruthy();
    // download-url を取らないので、attachment: の URL を src や href に出さない
    expect(container.querySelector("img")).toBeNull();
    expect(container.querySelector('a[href^="attachment:"]')).toBeNull();

    rerender(
      <QueryClientProvider client={new QueryClient()}>
        <AppContextProvider
          api={fakeApi({
            GET: {
              "/api/workspaces/{workspaceId}/members": () => ({ data: [] }),
              "/api/workspaces/{workspaceId}/teams": () => ({ data: [] }),
            },
          })}
          auth={{ getToken: () => Promise.resolve("t") } as unknown as Auth}
        >
          <Markdown
            workspaceId={ws}
            source={"[仕様.pdf](attachment:a1) と ![画面](attachment:a2)"}
            attachmentLink={({ attachmentId, children }) => <span data-testid="link">{`${attachmentId}:${String(children)}`}</span>}
            attachmentImage={({ attachmentId, alt }) => <span data-testid="image">{`${attachmentId}:${alt}`}</span>}
          />
        </AppContextProvider>
      </QueryClientProvider>,
    );
    expect(screen.getByTestId("link").textContent).toBe("a1:仕様.pdf");
    expect(screen.getByTestId("image").textContent).toBe("a2:画面");
  });

  it("ふつうのリンクは新しいタブで開く", () => {
    renderMarkdown(<Markdown workspaceId={ws} source={"[例](https://example.com)"} />);
    const link = screen.getByRole("link", { name: "例" });
    expect(link.getAttribute("href")).toBe("https://example.com");
    expect(link.getAttribute("target")).toBe("_blank");
    expect(link.getAttribute("rel")).toContain("noopener");
  });
});
