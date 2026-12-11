import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { inboxRoutes } from "../../testing/inboxRoutes";
import { sampleMembers, sampleNotifications, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { InboxPage } from "./InboxPage";

const [task1, task2, , task4, task5] = sampleTasks;
const ichiro = sampleMembers[1].principal;

// 今日・昨日・それ以前に分かれるよう、開いた時刻から作る
const hoursAgo = (h: number) => new Date(Date.now() - h * 60 * 60 * 1000).toISOString();
const daysAgo = (d: number, hour: number) => {
  const at = new Date();
  return new Date(at.getFullYear(), at.getMonth(), at.getDate() - d, hour).toISOString();
};
const [mentioned, commented, assigned, snoozed] = sampleNotifications;
const notifications = [
  { ...mentioned, createdAt: hoursAgo(0.5) },
  { ...assigned, read: false, createdAt: hoursAgo(1) },
  { ...commented, read: true, createdAt: daysAgo(1, 17) },
  {
    ...mentioned,
    id: "00000000-0000-4000-8000-000000000405",
    kind: "team_mentioned" as const,
    taskId: task5.id,
    taskKey: task5.key,
    taskTitle: task5.title,
    read: true,
    createdAt: daysAgo(1, 11),
  },
  {
    ...assigned,
    id: "00000000-0000-4000-8000-000000000406",
    kind: "status_changed" as const,
    taskId: task1.id,
    taskKey: task1.key,
    taskTitle: task1.title,
    actor: { kind: "user" as const, principal: ichiro },
    read: true,
    createdAt: daysAgo(4, 9),
  },
  snoozed,
];

const meta: Meta<typeof InboxPage> = {
  title: "features/InboxPage",
  component: InboxPage,
  args: { workspaceId: sampleWorkspace.id, onNavigate: () => {} },
  decorators: [(Story) => <div className="h-svh">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof InboxPage>;

export const 通常: Story = { decorators: [withApi(inboxRoutes({ notifications }).routes)] };

export const 空: Story = { decorators: [withApi(inboxRoutes({ notifications: [] }).routes)] };

const loading = inboxRoutes().routes;
export const 読み込み中: Story = {
  decorators: [
    withApi({ ...loading, GET: { ...loading.GET, "/api/workspaces/{workspaceId}/notifications": pendingRoute } }),
  ],
};

const failing = inboxRoutes().routes;
export const 読み込み失敗: Story = {
  decorators: [
    withApi({ ...failing, GET: { ...failing.GET, "/api/workspaces/{workspaceId}/notifications": failingRoute } }),
  ],
};

// スマホは一覧だけ。行を選ぶとタスクの詳細へ移る
export const スマホ: Story = {
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(inboxRoutes({ notifications }).routes)],
};

// 続きがある長い一覧(下までスクロールすると 50 件ずつ取る)
const many = Array.from({ length: 120 }, (_, i) => ({
  ...mentioned,
  id: `00000000-0000-4000-8000-0000000${String(5000 + i)}`,
  kind: (["mentioned", "assigned", "commented", "status_changed"] as const)[i % 4],
  taskId: [task2, task4][i % 2].id,
  taskKey: [task2, task4][i % 2].key,
  taskTitle: [task2, task4][i % 2].title,
  read: i > 3,
  createdAt: hoursAgo(i * 3),
}));
export const 長い一覧: Story = { decorators: [withApi(inboxRoutes({ notifications: many }).routes)] };
