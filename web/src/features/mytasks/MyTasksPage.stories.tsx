import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { myTasksRoutes, sampleMyTasks } from "../../testing/myTasksRoutes";
import { sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { todayString } from "../tasks/dates";
import { MyTasksPage } from "./MyTasksPage";

const meta: Meta<typeof MyTasksPage> = {
  title: "features/MyTasksPage",
  component: MyTasksPage,
  args: { workspaceId: sampleWorkspace.id, onOpenTask: () => {} },
};
export default meta;

type Story = StoryObj<typeof MyTasksPage>;

// 期限は開いた日からの相対(日曜に開くと「今週」は空になる)
const routes = myTasksRoutes({ tasks: sampleMyTasks(todayString()) });
const myTasksPath = "/api/workspaces/{workspaceId}/my-tasks";

export const 通常: Story = { decorators: [withApi(routes)] };

export const 空: Story = { decorators: [withApi(myTasksRoutes({ tasks: [] }))] };

export const 読み込み中: Story = {
  decorators: [withApi({ ...routes, GET: { ...routes.GET, [myTasksPath]: pendingRoute } })],
};

export const 読み込み失敗: Story = {
  decorators: [withApi({ ...routes, GET: { ...routes.GET, [myTasksPath]: failingRoute } })],
};

// スマホは表の代わりに 44px 以上の行
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(routes)],
};
