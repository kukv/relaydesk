import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";

type Schemas = components["schemas"];

// 結んだインストール(個人と組織)
export const sampleInstallations: Schemas["GitHubInstallation"][] = [
  { id: 7, account: "hanako", accountType: "User" },
  { id: 8, account: "relaydesk-org", accountType: "Organization" },
];

// タスクに紐づいた PR(状態ごとに 1 つ。レビュー・CI の組み合わせも散らす)
export const samplePullRequests: Schemas["PullRequest"][] = [
  {
    id: "00000000-0000-4000-8000-000000002001",
    repository: "relaydesk-org/web",
    number: 12,
    title: "WEB-2 タスクの一覧を作る",
    url: "https://github.com/relaydesk-org/web/pull/12",
    state: "open",
    review: "approved",
    ci: "success",
    updatedAt: "2026-12-10T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000002002",
    repository: "relaydesk-org/web",
    number: 15,
    title: "WEB-2 一覧の並べ替え",
    url: "https://github.com/relaydesk-org/web/pull/15",
    state: "draft",
    review: "none",
    ci: "pending",
    updatedAt: "2026-12-10T10:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000002003",
    repository: "relaydesk-org/api",
    number: 8,
    title: "WEB-2 一覧の API",
    url: "https://github.com/relaydesk-org/api/pull/8",
    state: "merged",
    review: "changes_requested",
    ci: "failure",
    updatedAt: "2026-12-09T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000002004",
    repository: "relaydesk-org/web",
    number: 9,
    title: "試しの実装",
    url: "https://github.com/relaydesk-org/web/pull/9",
    state: "closed",
    review: "none",
    ci: "none",
    updatedAt: "2026-12-08T09:00:00Z",
  },
];

/** GitHub 連携の偽の API。enabled が false なら連携は無効(インストールは空)。 */
export function githubRoutes(
  opts: {
    enabled?: boolean;
    canManage?: boolean;
    installations?: Schemas["GitHubInstallation"][];
  } = {},
) {
  const enabled = opts.enabled ?? true;
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/github": () => ({
        data: {
          enabled,
          canManage: enabled && (opts.canManage ?? true),
          installations: enabled ? (opts.installations ?? sampleInstallations) : [],
        },
      }),
    },
  };
  return { routes };
}
