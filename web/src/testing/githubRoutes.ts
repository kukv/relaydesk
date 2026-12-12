import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleWorkspace } from "./samples";

type Schemas = components["schemas"];
type Params = { params: { path: Record<string, string> }; body?: unknown };

// 結んだインストール(個人と組織)
export const sampleInstallations: Schemas["GitHubInstallation"][] = [
  { id: 7, account: "hanako", accountType: "User", repositoryCount: 1 },
  { id: 8, account: "relaydesk-org", accountType: "Organization", repositoryCount: 3 },
];

// ワークスペースのリポジトリ(名前の順)
export const sampleRepositories: Schemas["GitHubRepository"][] = [
  { id: 101, fullName: "relaydesk-org/api", private: true, url: "https://github.com/relaydesk-org/api" },
  { id: 102, fullName: "relaydesk-org/docs", private: false, url: "https://github.com/relaydesk-org/docs" },
  { id: 103, fullName: "relaydesk-org/web", private: true, url: "https://github.com/relaydesk-org/web" },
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

// 戻りの画面の候補: つなげる 2 つ・このワークスペース・ほかのワークスペース
export const sampleCandidates: Schemas["GitHubInstallCandidate"][] = [
  { id: 5, account: "ichiro", accountType: "User", boundHere: false, boundElsewhere: false },
  { id: 7, account: "relaydesk-org", accountType: "Organization", boundHere: false, boundElsewhere: false },
  { id: 8, account: "hanako", accountType: "User", boundHere: true, boundElsewhere: false },
  { id: 9, account: "other-org", accountType: "Organization", boundHere: false, boundElsewhere: true },
];

/**
 * GitHub 連携の偽の API。プロジェクトの紐づけ(PUT)は state を変えるので、取り直すと結果が出る。
 * enabled が false なら連携は無効(インストールは空)。
 */
export function githubRoutes(
  opts: {
    enabled?: boolean;
    canManage?: boolean;
    installations?: Schemas["GitHubInstallation"][];
    repositories?: Schemas["GitHubRepository"][];
    projectRepositories?: Schemas["ProjectRepository"][];
    canEdit?: boolean;
    candidates?: Schemas["GitHubInstallCandidate"][];
  } = {},
) {
  const enabled = opts.enabled ?? true;
  const repositories = opts.repositories ?? sampleRepositories;
  const state = {
    projectRepositories: structuredClone(
      opts.projectRepositories ?? [{ repository: sampleRepositories[2], isDefault: true }],
    ),
  };
  const projectRepositories = () => ({ canEdit: opts.canEdit ?? true, repositories: state.projectRepositories });
  const routes: FakeRoutes = {
    GET: {
      // 戻りの画面がつなぐ先のワークスペースの名前を出す
      "/api/workspaces/{workspaceId}": () => ({ data: sampleWorkspace }),
      "/api/workspaces/{workspaceId}/github": () => ({
        data: {
          enabled,
          canManage: enabled && (opts.canManage ?? true),
          installations: enabled ? (opts.installations ?? sampleInstallations) : [],
        },
      }),
      "/api/workspaces/{workspaceId}/github/repositories": () => ({ data: repositories }),
      "/api/workspaces/{workspaceId}/projects/{projectId}/repositories": () => ({ data: projectRepositories() }),
    },
    POST: {
      "/api/workspaces/{workspaceId}/github/install": () => ({
        data: { url: "https://github.com/apps/relaydesk/installations/new" },
      }),
      "/api/workspaces/{workspaceId}/github/connect": () => ({
        data: { url: "https://github.com/login/oauth/authorize?client_id=x" },
      }),
      "/api/github/oauth": () => ({
        data: { workspaceId: sampleWorkspace.id, candidates: opts.candidates ?? sampleCandidates },
      }),
      "/api/github/installations": () => ({ data: { workspaceId: sampleWorkspace.id } }),
    },
    PUT: {
      "/api/workspaces/{workspaceId}/projects/{projectId}/repositories": (init) => {
        const input = (init as Params).body as Schemas["ProjectRepositoriesInput"];
        state.projectRepositories = input.repositories.map((c) => ({
          repository: repositories.find((r) => r.id === c.id) ?? { ...sampleRepositories[0], id: c.id },
          isDefault: c.isDefault,
        }));
        return { data: projectRepositories() };
      },
    },
  };
  return { routes, state };
}
