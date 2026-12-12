import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { InvitationsPage } from "./InvitationsPage";

const me = {
  id: "00000000-0000-4000-8000-0000000000a1",
  displayName: "佐藤 花子",
  emailVerified: true,
  systemAdmin: false,
};

const invitations = [
  {
    id: "00000000-0000-4000-8000-000000000e01",
    workspaceId: sampleWorkspace.id,
    workspaceName: sampleWorkspace.name,
    expiresAt: "2026-12-13T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000e02",
    workspaceId: "00000000-0000-4000-8000-000000000002",
    workspaceName: "運用チーム",
    expiresAt: "2026-12-13T18:30:00Z",
  },
];

const meta: Meta<typeof InvitationsPage> = {
  title: "features/InvitationsPage",
  component: InvitationsPage,
  args: { me, onOpenWorkspace: () => {}, onOpenAdmin: () => {}, onSignOut: () => {} },
};
export default meta;

type Story = StoryObj<typeof InvitationsPage>;

export const WithInvitations: Story = {
  decorators: [withApi({ GET: { "/api/me/invitations": () => ({ data: invitations }) } })],
};

// 所属がある人がアカウントのメニューから来た(ワークスペースへ戻るリンク)
export const FromWorkspace: Story = {
  args: { onBackToWorkspace: () => {} },
  decorators: [withApi({ GET: { "/api/me/invitations": () => ({ data: invitations }) } })],
};

export const Empty: Story = {
  decorators: [withApi({ GET: { "/api/me/invitations": () => ({ data: [] }) } })],
};

// 所属が無いシステム管理者の最初の起動
export const SystemAdminFirstRun: Story = {
  args: { me: { ...me, systemAdmin: true } },
  decorators: [withApi({ GET: { "/api/me/invitations": () => ({ data: [] }) } })],
};

export const Loading: Story = {
  decorators: [withApi({ GET: { "/api/me/invitations": pendingRoute } })],
};

export const Failed: Story = {
  decorators: [withApi({ GET: { "/api/me/invitations": failingRoute } })],
};
