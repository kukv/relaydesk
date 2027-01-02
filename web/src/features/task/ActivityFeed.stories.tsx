import type { Meta, StoryObj } from "@storybook/react-vite";
import { fn } from "storybook/test";
import type { components } from "../../api/schema.gen";
import {
  sampleActivities,
  sampleComments,
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProject,
  sampleProperties,
  sampleStatuses,
  sampleTasks,
  sampleTeams,
  sampleWorkspace,
} from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { taskRoutes } from "../../testing/taskRoutes";
import { ActivityFeed } from "./ActivityFeed";

type Schemas = components["schemas"];

const [hanako, ichiro] = sampleMembers;
const coder: Schemas["Member"] = {
  principal: { kind: "agent", id: "00000000-0000-4000-8000-0000000000e1" },
  displayName: "coder",
  role: "member",
  serviceAccount: false,
  automation: false,
};
const members = [...sampleMembers, coder];

// 人・エージェント(誰の依頼か)・ルール・GitHub 連携の行を混ぜる
const activities: Schemas["Activity"][] = [
  ...sampleActivities,
  {
    id: "00000000-0000-4000-8000-000000000311",
    kind: "updated",
    actor: { kind: "agent", principal: coder.principal, onBehalfOf: hanako.principal },
    changes: [{ field: "labels", from: [], to: [sampleLabels[0].id] }],
    at: "2026-12-10T09:30:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000312",
    kind: "updated",
    actor: { kind: "rule", ruleId: "00000000-0000-4000-8000-000000000f01" },
    changes: [{ field: "due_date", from: null, to: "2026-12-20" }],
    at: "2026-12-10T12:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000313",
    kind: "pull_request_linked",
    actor: { kind: "github" },
    changes: [],
    pullRequest: { repository: "relaydesk-org/web", number: 12, url: "https://github.com/relaydesk-org/web/pull/12" },
    at: "2026-12-11T09:00:00Z",
  },
  {
    id: "00000000-0000-4000-8000-000000000314",
    kind: "pull_request_unlinked",
    actor: { kind: "user", principal: hanako.principal },
    changes: [],
    pullRequest: { repository: "relaydesk-org/web", number: 9, url: "https://github.com/relaydesk-org/web/pull/9" },
    at: "2026-12-11T10:00:00Z",
  },
];

const meta: Meta<typeof ActivityFeed> = {
  title: "features/ActivityFeed",
  component: ActivityFeed,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    taskId: sampleTasks[1].id,
    activities,
    comments: sampleComments,
    lookups: {
      members,
      teams: sampleTeams,
      statuses: sampleStatuses,
      labels: sampleLabels,
      milestones: sampleMilestones,
      properties: sampleProperties,
    },
    meId: hanako.principal.id,
    canComment: true,
    onNavigate: fn(),
  },
  decorators: [(Story) => <div className="max-w-2xl bg-surface p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof ActivityFeed>;

const routes = taskRoutes().routes;

export const 通常: Story = { decorators: [withApi(routes)] };

export const 空: Story = { args: { activities: [], comments: [] }, decorators: [withApi(routes)] };

// コメントできない人(Viewer)は返信・編集・削除を出さない
export const 閲覧のみ: Story = { args: { canComment: false }, decorators: [withApi(routes)] };

// 他の人(鈴木 一郎)として見る。自分のコメントが無いので編集・削除のメニューは出ない
export const 他の人として見る: Story = { args: { meId: ichiro.principal.id }, decorators: [withApi(routes)] };

export const 古いコメントがある: Story = {
  args: { olderComments: { loading: false, failed: false, onLoad: fn() } },
};

export const 古いコメントの読み込み失敗: Story = {
  args: { olderComments: { loading: false, failed: true, onLoad: fn() } },
};

export const 古いコメントの読み込み中: Story = {
  args: { olderComments: { loading: true, failed: false, onLoad: fn() } },
};

export const 古い履歴がある: Story = {
  args: { olderActivities: { loading: false, failed: false, onLoad: fn() } },
};
