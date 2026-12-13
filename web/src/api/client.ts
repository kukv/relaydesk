import createClient, { type Middleware } from "openapi-fetch";
import type { paths } from "./schema.gen";

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export type Api = ReturnType<typeof createClient<paths>>;

async function toApiError(response: Response): Promise<ApiError> {
  try {
    const body = (await response.clone().json()) as { code?: string; message?: string };
    return new ApiError(
      response.status,
      body.code ?? "internal",
      body.message ?? response.statusText,
    );
  } catch {
    return new ApiError(response.status, "internal", response.statusText);
  }
}

export function createApi(
  getToken: () => Promise<string | null>,
  onUnauthorized: () => void,
  // 無効にされた利用者(403・code account_disabled)。全 API が同じ応答になるので、ここでまとめて受ける
  onAccountDisabled: () => void = () => {},
): Api {
  const middleware: Middleware = {
    async onRequest({ request }) {
      const token = await getToken();
      if (token !== null) {
        request.headers.set("Authorization", `Bearer ${token}`);
      }
      return request;
    },
    async onResponse({ response }) {
      if (response.ok) {
        return response;
      }
      if (response.status === 401) {
        onUnauthorized();
      }
      const error = await toApiError(response);
      if (error.status === 403 && error.code === "account_disabled") {
        onAccountDisabled();
      }
      throw error;
    },
  };

  const api = createClient<paths>({ baseUrl: window.location.origin });
  api.use(middleware);
  return api;
}
