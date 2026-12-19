export type PublicConfig = {
  issuer: string;
  clientId: string;
  redirectUri: string;
  postLogoutRedirectUri: string;
  scope: string;
  /** Claude などに登録する MCP の口の URL(MCP_URL + "/mcp")。MCP_URL が無ければ出ない(接続中のアプリは無効) */
  mcpUrl?: string;
};

export async function loadConfig(): Promise<PublicConfig> {
  const response = await fetch("/config.json");
  if (!response.ok) {
    throw new Error(`failed to load /config.json: ${response.status}`);
  }
  return (await response.json()) as PublicConfig;
}
