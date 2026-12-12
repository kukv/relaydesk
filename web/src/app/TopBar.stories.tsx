import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleWorkspace } from "../testing/samples";
import { sampleInvitation, shellRoutes } from "../testing/shellRoutes";
import { withApi } from "../testing/StoryProviders";
import { TopBar } from "./TopBar";

const meta: Meta<typeof TopBar> = {
  title: "app/TopBar",
  component: TopBar,
  args: { workspaceId: sampleWorkspace.id, onNavigate: () => {}, onSignOut: () => {} },
  globals: { viewport: { value: "mobile", isRotated: false } },
};
export default meta;

type Story = StoryObj<typeof TopBar>;

export const Default: Story = { decorators: [withApi(shellRoutes())] };

// アカウントのメニューに「システム管理」が出る
export const SystemAdmin: Story = { decorators: [withApi(shellRoutes({ systemAdmin: true }))] };

// 未応答の招待があるとアカウントのメニューのボタンに印が付き、メニューに「招待(1 件)」が出る
export const WithInvitation: Story = { decorators: [withApi(shellRoutes({ invitations: [sampleInvitation] }))] };
