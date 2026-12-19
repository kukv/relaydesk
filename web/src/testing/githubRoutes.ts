import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleWorkspace } from "./samples";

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
    kind: "closes",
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
    kind: "closes",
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
    kind: "closes",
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
    kind: "closes",
    review: "none",
    ci: "none",
    updatedAt: "2026-12-08T09:00:00Z",
  },
];

// ワークスペースに登録した App(例の値)
export const sampleApp: Schemas["GitHubApp"] = {
  name: "your-app",
  slug: "your-app",
  url: "https://github.com/apps/your-app",
  owner: "your-org",
  ownerType: "Organization",
  installUrl: "https://github.com/apps/your-app/installations/new",
};

// ワークスペースに登録したレビュー用の App(例の値)
export const sampleReviewerApp: Schemas["GitHubApp"] = {
  name: "your-app-reviewer",
  slug: "your-app-reviewer",
  url: "https://github.com/apps/your-app-reviewer",
  owner: "your-org",
  ownerType: "Organization",
  installUrl: "https://github.com/apps/your-app-reviewer/installations/new",
};

// エージェントがレビューを読んでよい App(例の値)
export const sampleReviewApps: Schemas["GitHubReviewApp"][] = [
  { userId: 1000, slug: "coderabbitai" },
  { userId: 1001, slug: "your-review-app" },
];

/**
 * GitHub 連携の偽の API。enabled が false なら連携は無効(インストールは空)。
 * app は既定で sampleApp、null なら App の登録が無い。App の削除は覚え、次の読み込みから App を返さない。
 * reviewApps(レビューを読む App)は既定で空。足し引きを覚える。
 * reviewerApp(レビュー用の App)は既定で無い。削除を覚え、App を消しても残る。reviewerAppOwnerMismatch は既定で false
 * (App とレビュー用の App の両方があるときだけ効く)。
 * 既存の App の登録は、実装用なら sampleApp、レビュー用なら sampleReviewerApp を登録したことにする。鍵の入れ替えは今の App を返す。
 */
export function githubRoutes(
  opts: {
    enabled?: boolean;
    canManage?: boolean;
    installations?: Schemas["GitHubInstallation"][];
    app?: Schemas["GitHubApp"] | null;
    reviewApps?: Schemas["GitHubReviewApp"][];
    reviewerApp?: Schemas["GitHubApp"];
    reviewerInstallations?: Schemas["GitHubInstallation"][];
    reviewerAppOwnerMismatch?: boolean;
    workspaceId?: string;
  } = {},
) {
  const enabled = opts.enabled ?? true;
  const state = {
    app: enabled ? (opts.app === undefined ? sampleApp : (opts.app ?? undefined)) : undefined,
    reviewApps: opts.reviewApps ?? [],
    reviewerApp: opts.reviewerApp,
  };
  const routes: FakeRoutes = {
    GET: {
      "/api/workspaces/{workspaceId}/github": () => ({
        data: {
          enabled,
          canManage: enabled && (opts.canManage ?? true),
          installations: enabled && state.app !== undefined ? (opts.installations ?? sampleInstallations) : [],
          reviewApps: state.reviewApps,
          reviewerInstallations: state.reviewerApp !== undefined ? (opts.reviewerInstallations ?? sampleInstallations) : [],
          reviewerAppOwnerMismatch:
            state.app !== undefined && state.reviewerApp !== undefined && (opts.reviewerAppOwnerMismatch ?? false),
          ...(state.app !== undefined && { app: state.app }),
          ...(state.reviewerApp !== undefined && { reviewerApp: state.reviewerApp }),
        },
      }),
    },
    POST: {
      "/api/workspaces/{workspaceId}/github/app-manifest": () => ({
        data: {
          url: "https://github.com/organizations/your-org/settings/apps/new?state=sample-state",
          manifest: '{"name":"relaydesk-your-org","url":"https://example.com"}',
        },
      }),
      "/api/workspaces/{workspaceId}/github/reviewer-app-manifest": () => ({
        data: {
          url: "https://github.com/organizations/your-org/settings/apps/new?state=sample-reviewer-state",
          manifest: '{"name":"your-app-reviewer","url":"https://example.com"}',
        },
      }),
      "/api/workspaces/{workspaceId}/github/review-apps": (init) => {
        const { slug } = (init as { body: Schemas["GitHubReviewAppInput"] }).body;
        const added = { userId: 2000 + state.reviewApps.length, slug };
        state.reviewApps = [...state.reviewApps, added];
        return { data: added };
      },
      "/api/github/app-manifests/conversions": () => ({
        data: { workspaceId: opts.workspaceId ?? sampleWorkspace.id },
      }),
      "/api/workspaces/{workspaceId}/github/app": () => {
        state.app = sampleApp;
        return { data: state.app };
      },
      "/api/workspaces/{workspaceId}/github/reviewer-app": () => {
        state.reviewerApp = sampleReviewerApp;
        return { data: state.reviewerApp };
      },
    },
    PUT: {
      "/api/workspaces/{workspaceId}/github/app/private-key": () => ({ data: state.app }),
      "/api/workspaces/{workspaceId}/github/reviewer-app/private-key": () => ({ data: state.reviewerApp }),
    },
    DELETE: {
      "/api/workspaces/{workspaceId}/github/app": () => {
        state.app = undefined;
        return {};
      },
      "/api/workspaces/{workspaceId}/github/reviewer-app": () => {
        state.reviewerApp = undefined;
        return {};
      },
      "/api/workspaces/{workspaceId}/github/review-apps/{userId}": (init) => {
        const { userId } = (init as { params: { path: { userId: number } } }).params.path;
        state.reviewApps = state.reviewApps.filter((a) => a.userId !== userId);
        return {};
      },
    },
  };
  return { routes, state };
}
