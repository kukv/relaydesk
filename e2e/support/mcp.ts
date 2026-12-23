import { type APIRequestContext, type APIResponse, expect, type Page } from "@playwright/test";

// MCP のクライアント(Claude など)の代わりをする補助。OAuth の口と /mcp は request で直接叩き、
// 利用者が操作する承認画面はブラウザで開く。

// mcp モードの公開 URL(playwright.config.ts の 2 つ目の webServer)。
export const mcpURL = "http://localhost:58091";

const resource = `${mcpURL}/mcp`;

// PKCE の値(RFC 7636 Appendix B の例。server/cmd/relaydesk/mcp_test.go と同じ)。
const codeVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk";
const codeChallenge = "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM";

// 依頼するアプリ。redirectUri は認可のときの戻り先。
export type McpClient = { id: string; redirectUri: string; state: string };

// loopback の戻り先。何も待ち受けていないが、catchRedirects がブラウザの移動を止める。
export const loopbackRedirect = "http://127.0.0.1:58099/callback";

export const claudeRedirect = "https://claude.ai/api/mcp/auth_callback";

// 動的クライアント登録(RFC 7591)。
export async function registerClient(
  request: APIRequestContext,
  name: string,
  redirectUri: string,
): Promise<McpClient> {
  const res = await request.post(`${mcpURL}/oauth/register`, {
    data: { client_name: name, redirect_uris: [redirectUri] },
  });
  expect(res.status()).toBe(201);
  const body: { client_id: string } = await res.json();
  return { id: body.client_id, redirectUri, state: `state-${body.client_id}` };
}

// アプリがブラウザで開く認可の URL。承認画面へ移る。
export function authorizeUrl(client: McpClient): string {
  const query = new URLSearchParams({
    response_type: "code",
    client_id: client.id,
    redirect_uri: client.redirectUri,
    code_challenge: codeChallenge,
    code_challenge_method: "S256",
    state: client.state,
    resource,
  });
  return `${mcpURL}/oauth/authorize?${query}`;
}

// 戻り先への移動をブラウザの中で止めて、代わりの画面を返す。外(claude.ai)にも、戻り先の port にも要求を出さない。
export async function catchRedirects(page: Page, redirectUri: string): Promise<void> {
  await page.context().route(`${new URL(redirectUri).origin}/**`, (route) =>
    route.fulfill({ contentType: "text/html; charset=utf-8", body: "<!DOCTYPE html><title>戻り先</title>" }),
  );
}

// 承認画面で答えた後、戻り先へ移るまで待って、付いてきたパラメータを返す。catchRedirects の後に使う。
export async function redirectedParams(page: Page, client: McpClient): Promise<URLSearchParams> {
  await page.waitForURL((url) => `${url.origin}${url.pathname}` === client.redirectUri);
  return new URL(page.url()).searchParams;
}

// 認可コードをアクセストークンに換える。
export async function exchangeCode(request: APIRequestContext, client: McpClient, code: string): Promise<string> {
  const res = await request.post(`${mcpURL}/oauth/token`, {
    form: {
      grant_type: "authorization_code",
      client_id: client.id,
      code,
      code_verifier: codeVerifier,
      redirect_uri: client.redirectUri,
      resource,
    },
  });
  expect(res.status()).toBe(200);
  const body: { access_token: string } = await res.json();
  return body.access_token;
}

// /mcp へ JSON-RPC を 1 つ送る(Streamable HTTP。Accept は両方が要る)。
export function postMcp(request: APIRequestContext, token: string, message: object): Promise<APIResponse> {
  return request.post(resource, {
    headers: { Authorization: `Bearer ${token}`, Accept: "application/json, text/event-stream" },
    data: { jsonrpc: "2.0", ...message },
  });
}

export const initializeMessage = {
  id: 1,
  method: "initialize",
  params: { protocolVersion: "2025-06-18", capabilities: {}, clientInfo: { name: "relaydesk-e2e", version: "0" } },
};

// 応答は SSE で返るので、data の行の JSON-RPC の結果を取り出す。
async function rpcResult(res: APIResponse): Promise<Record<string, unknown>> {
  expect(res.status()).toBe(200);
  const data = (await res.text()).split("\n").find((line) => line.startsWith("data: "));
  expect(data).toBeDefined();
  const message: { result?: Record<string, unknown>; error?: unknown } = JSON.parse(data!.slice("data: ".length));
  expect(message.error).toBeUndefined();
  return message.result!;
}

// initialize して、道具を呼んで構造化した結果を返す関数を返す。
export async function connectMcp(request: APIRequestContext, token: string) {
  await rpcResult(await postMcp(request, token, initializeMessage));
  const initialized = await postMcp(request, token, { method: "notifications/initialized" });
  expect(initialized.status()).toBe(202);
  let id = initializeMessage.id;
  return async <T>(name: string, args: object = {}): Promise<T> => {
    const params = { name, arguments: args };
    const result = await rpcResult(await postMcp(request, token, { id: ++id, method: "tools/call", params }));
    expect(result.isError, JSON.stringify(result.content)).toBeFalsy();
    return result.structuredContent as T;
  };
}
