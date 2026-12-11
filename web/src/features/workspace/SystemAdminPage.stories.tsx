import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { withApi } from "../../testing/StoryProviders";
import { SystemAdminPage } from "./SystemAdminPage";

const admins = [
  { id: "00000000-0000-4000-8000-0000000000a1", displayName: "佐藤 花子", email: "hanako@example.com" },
  { id: "00000000-0000-4000-8000-0000000000a2", displayName: "鈴木 一郎" },
];

const meta: Meta<typeof SystemAdminPage> = {
  title: "features/SystemAdminPage",
  component: SystemAdminPage,
  args: { meId: admins[0].id, onBack: () => {}, onOpenWorkspace: () => {} },
};
export default meta;

type Story = StoryObj<typeof SystemAdminPage>;

export const Default: Story = {
  decorators: [withApi({ GET: { "/api/system/admins": () => ({ data: admins }) } })],
};

export const Failed: Story = {
  decorators: [withApi({ GET: { "/api/system/admins": failingRoute } })],
};
