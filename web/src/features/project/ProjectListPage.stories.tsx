import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { shellRoutes } from "../../testing/shellRoutes";
import { withApi } from "../../testing/StoryProviders";
import { ProjectListPage } from "./ProjectListPage";

const meta: Meta<typeof ProjectListPage> = {
  title: "features/ProjectListPage",
  component: ProjectListPage,
  args: { workspaceId: sampleWorkspace.id, onOpenProject: () => {} },
  globals: { viewport: { value: "mobile", isRotated: false } },
};
export default meta;

type Story = StoryObj<typeof ProjectListPage>;

export const Default: Story = { decorators: [withApi(shellRoutes())] };

export const Empty: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects": () => ({ data: [] }) } })],
};

export const Loading: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects": pendingRoute } })],
};

export const Failed: Story = {
  decorators: [withApi({ GET: { "/api/workspaces/{workspaceId}/projects": failingRoute } })],
};

// viewer にはプロジェクトの作成のボタンが出ない
export const Viewer: Story = { decorators: [withApi(shellRoutes({ role: "viewer" }))] };

// アーカイブ済みは一覧の下の「アーカイブ済み(n)」に畳む
export const WithArchived: Story = {
  decorators: [
    withApi({
      GET: {
        ...shellRoutes().GET,
        "/api/workspaces/{workspaceId}/projects": () => ({
          data: [
            sampleProject,
            { ...sampleProject, id: "archived-1", key: "OLD", name: "終わった案件", archived: true },
          ],
        }),
      },
      POST: shellRoutes().POST,
    }),
  ],
};

// サイドメニューの「アーカイブ済み」の行き先。アーカイブ済みだけを並べる
export const ArchivedOnly: Story = {
  args: { archived: true },
  decorators: [
    withApi({
      GET: {
        ...shellRoutes().GET,
        "/api/workspaces/{workspaceId}/projects": () => ({
          data: [
            sampleProject,
            { ...sampleProject, id: "archived-1", key: "OLD", name: "終わった案件", archived: true },
          ],
        }),
      },
      POST: shellRoutes().POST,
    }),
  ],
};

export const ArchivedEmpty: Story = {
  args: { archived: true },
  decorators: [withApi(shellRoutes())],
};

// 4 つのステータスのアイコンの色(ToDo・Cancel は無彩、In Progress は警告色、Done は成功色)
export const AllStatuses: Story = {
  decorators: [
    withApi({
      GET: {
        ...shellRoutes().GET,
        "/api/workspaces/{workspaceId}/projects": () => ({
          data: [
            { ...sampleProject, id: "s-1", key: "TODO", name: "未着手の案件", status: "not_started" },
            sampleProject,
            { ...sampleProject, id: "s-3", key: "DONE", name: "完了した案件", status: "done" },
            { ...sampleProject, id: "s-4", key: "CNCL", name: "中止した案件", status: "canceled" },
          ],
        }),
      },
      POST: shellRoutes().POST,
    }),
  ],
};
