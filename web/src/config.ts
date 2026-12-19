export type PublicConfig = {
  issuer: string;
  clientId: string;
  redirectUri: string;
  postLogoutRedirectUri: string;
  scope: string;
  /** MCP(接続中のアプリ)が有効か。PUBLIC_URL が無ければ偽 */
  mcpEnabled: boolean;
};

export async function loadConfig(): Promise<PublicConfig> {
  const response = await fetch("/config.json");
  if (!response.ok) {
    throw new Error(`failed to load /config.json: ${response.status}`);
  }
  return (await response.json()) as PublicConfig;
}
