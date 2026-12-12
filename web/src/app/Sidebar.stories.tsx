import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleWorkspace } from "../testing/samples";
import { sampleInvitation, shellRoutes } from "../testing/shellRoutes";
import { withApi } from "../testing/StoryProviders";
import { Sidebar } from "./Sidebar";

const meta: Meta<typeof Sidebar> = {
  title: "app/Sidebar",
  component: Sidebar,
  args: {
    workspaceId: sampleWorkspace.id,
    pathname: `/w/${sampleWorkspace.id}/inbox`,
    onNavigate: () => {},
    onSearch: () => {},
    onCreateProject: () => {},
    onSignOut: () => {},
  },
  decorators: [
    (Story) => (
      <div className="h-[720px]">
        <Story />
      </div>
    ),
  ],
};
export default meta;

type Story = StoryObj<typeof Sidebar>;

export const Default: Story = { decorators: [withApi(shellRoutes())] };

// viewer にはプロジェクトの作成の + が出ない
export const Viewer: Story = { decorators: [withApi(shellRoutes({ role: "viewer" }))] };

// アカウントのメニューに「システム管理」が出る
export const SystemAdmin: Story = { decorators: [withApi(shellRoutes({ systemAdmin: true }))] };

// 未応答の招待があるとアカウントのメニューのボタンに印が付き、メニューに「招待(1 件)」が出る
export const WithInvitation: Story = { decorators: [withApi(shellRoutes({ invitations: [sampleInvitation] }))] };
