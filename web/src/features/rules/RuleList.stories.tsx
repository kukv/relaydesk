import type { Meta, StoryObj } from "@storybook/react-vite";
import { failingRoute, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleProperties, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { RuleList } from "./RuleList";

// projectRoutes はワークスペースの層の一覧・定義の一覧・ルールの書き込みも持つ
const meta: Meta<typeof RuleList> = {
  title: "features/RuleList",
  component: RuleList,
  args: {
    workspaceId: sampleWorkspace.id,
    canEdit: true,
    onCreate: () => {},
    onEdit: () => {},
    onNavigate: () => {},
  },
  decorators: [(Story) => <div className="max-w-3xl bg-ground p-6">{Story()}</div>],
};
export default meta;

type Story = StoryObj<typeof RuleList>;

const workspaceRules = "/api/workspaces/{workspaceId}/rules";
const properties = "/api/workspaces/{workspaceId}/properties";

// ワークスペースの共通の定義(projectRoutes には無い)を足し、GET の 1 つを差し替える
function routes(path?: string, route?: FakeRoute): FakeRoutes {
  const base = projectRoutes();
  return {
    ...base,
    GET: {
      ...base.GET,
      [properties]: () => ({ data: sampleProperties }),
      ...(path !== undefined && route !== undefined ? { [path]: route } : {}),
    },
  };
}

// 壊れたルール(無効・「動いていません」)を含む
export const 通常: Story = { decorators: [withApi(routes())] };

export const 読むだけ: Story = { args: { canEdit: false }, decorators: [withApi(routes())] };

export const プロジェクトの層: Story = { args: { projectId: sampleProject.id }, decorators: [withApi(routes())] };

export const 空: Story = { decorators: [withApi(routes(workspaceRules, () => ({ data: [] })))] };

export const 読み込み中: Story = { decorators: [withApi(routes(workspaceRules, pendingRoute))] };

export const 読み込み失敗: Story = { decorators: [withApi(routes(workspaceRules, failingRoute))] };
