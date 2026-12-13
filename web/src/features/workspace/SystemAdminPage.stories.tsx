import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute } from "../../testing/fakeApi";
import { withApi } from "../../testing/StoryProviders";
import { SystemAdminPage } from "./SystemAdminPage";

const admins = [
  { id: "00000000-0000-4000-8000-0000000000a1", displayName: "佐藤 花子", email: "hanako@example.com", disabled: false },
  { id: "00000000-0000-4000-8000-0000000000a2", displayName: "鈴木 一郎", disabled: true },
];

const disabledUsers = [
  {
    id: "00000000-0000-4000-8000-0000000000b1",
    displayName: "田中 太郎",
    email: "taro@example.com",
    disabledAt: "2026-12-10T09:00:00Z",
  },
];

const meta: Meta<typeof SystemAdminPage> = {
  title: "features/SystemAdminPage",
  component: SystemAdminPage,
  args: { meId: admins[0].id, onBack: () => {}, onOpenWorkspace: () => {} },
};
export default meta;

type Story = StoryObj<typeof SystemAdminPage>;

export const Default: Story = {
  decorators: [
    withApi({
      GET: {
        "/api/system/admins": () => ({ data: admins }),
        "/api/system/disabled-users": () => ({ data: disabledUsers }),
      },
    }),
  ],
};

export const Empty: Story = {
  decorators: [
    withApi({
      GET: {
        "/api/system/admins": () => ({ data: admins.slice(0, 1) }),
        "/api/system/disabled-users": () => ({ data: [] }),
      },
    }),
  ],
};

export const Failed: Story = {
  decorators: [
    withApi({
      GET: { "/api/system/admins": failingRoute, "/api/system/disabled-users": failingRoute },
    }),
  ],
};
