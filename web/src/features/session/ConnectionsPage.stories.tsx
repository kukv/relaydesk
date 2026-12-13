import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { withApi } from "../../testing/StoryProviders";
import { ConnectionsPage } from "./ConnectionsPage";

const path = "/api/me/oauth-connections";

const connections = [
  {
    id: "00000000-0000-4000-8000-000000000c01",
    clientName: "Claude Code",
    connectedAt: "2026-12-10T09:00:00Z",
    lastUsedAt: "2026-12-12T10:30:00Z",
  },
  { id: "00000000-0000-4000-8000-000000000c02", clientName: "Codex", connectedAt: "2026-12-11T09:00:00Z" },
];

const meta: Meta<typeof ConnectionsPage> = {
  title: "features/ConnectionsPage",
  component: ConnectionsPage,
  args: { onBack: () => {} },
};
export default meta;

type Story = StoryObj<typeof ConnectionsPage>;

export const Default: Story = {
  decorators: [withApi({ GET: { [path]: () => ({ data: connections }) } })],
};

export const Empty: Story = {
  decorators: [withApi({ GET: { [path]: () => ({ data: [] }) } })],
};

export const Loading: Story = {
  decorators: [withApi({ GET: { [path]: pendingRoute } })],
};

export const Failed: Story = {
  decorators: [withApi({ GET: { [path]: failingRoute } })],
};

/** MCP が無効(PUBLIC_URL が無い)な relaydesk で開いた */
export const McpDisabled: Story = {
  decorators: [
    withApi({
      GET: {
        [path]: () => Promise.reject(new ApiError(404, "not_found", "not found")),
      },
    }),
  ],
};
