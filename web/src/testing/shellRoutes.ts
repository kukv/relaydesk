import type { components } from "../api/schema.gen";
import type { FakeRoutes } from "./fakeApi";
import { sampleMembers, sampleProject, sampleWorkspace } from "./samples";
import { sampleSearchResult } from "./searchRoutes";

type Schemas = components["schemas"];

const otherWorkspace: Schemas["Workspace"] = {
  id: "00000000-0000-4000-8000-000000000002",
  name: "運用チーム",
  description: "",
};

// 届いている招待(アカウントのメニューのボタンに印が付く)
export const sampleInvitation: Schemas["MyInvitation"] = {
  id: "00000000-0000-4000-8000-000000000f01",
  workspaceId: otherWorkspace.id,
  workspaceName: "デザインチーム",
  expiresAt: "2099-01-01T00:00:00Z",
};

const privateProject: Schemas["Project"] = {
  ...sampleProject,
  id: "00000000-0000-4000-8000-000000000c02",
  key: "OPS",
  name: "サーバー基盤",
  visibility: "private",
};

// シェル(サイドメニュー・下部メニュー)の Story 用の偽の API。ログイン中は sampleMembers[0](admin)
export function shellRoutes(
  opts: { role?: Schemas["WorkspaceRole"]; systemAdmin?: boolean; invitations?: Schemas["MyInvitation"][] } = {},
): FakeRoutes {
  const [me, ...rest] = sampleMembers;
  return {
    POST: {
      "/api/session": () => ({
        data: {
          id: me.principal.id,
          displayName: me.displayName,
          emailVerified: true,
          systemAdmin: opts.systemAdmin ?? false,
        },
      }),
    },
    GET: {
      "/api/workspaces": () => ({ data: [sampleWorkspace, otherWorkspace] }),
      // アカウントのメニューの「招待」の件数
      "/api/me/invitations": () => ({ data: opts.invitations ?? [] }),
      "/api/workspaces/{workspaceId}/members": () => ({
        data: [{ ...me, role: opts.role ?? me.role }, ...rest],
      }),
      "/api/workspaces/{workspaceId}/projects": () => ({ data: [sampleProject, privateProject] }),
      "/api/workspaces/{workspaceId}/teams": () => ({ data: [{ id: "t1", name: "基盤チーム", members: [] }] }),
      "/api/workspaces/{workspaceId}/notifications/unread-count": (init) => {
        const ws = (init as { params: { path: { workspaceId: string } } }).params.path.workspaceId;
        return { data: { count: ws === sampleWorkspace.id ? 3 : 2 } };
      },
      // 受信箱の一覧(シェルの Story は受信箱を開く)
      "/api/workspaces/{workspaceId}/notifications": () => ({ data: [] }),
      // / で開く検索
      "/api/workspaces/{workspaceId}/search": () => ({ data: sampleSearchResult }),
    },
  };
}
