import type { Meta, StoryObj } from "@storybook/react-vite";
import { ApiError } from "../../api/client";
import { failingRoute, pendingRoute, type FakeRoute, type FakeRoutes } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import {
  sampleLabels,
  sampleMembers,
  sampleProject,
  sampleProjectRules,
  sampleProperties,
  sampleStatuses,
  sampleWorkspace,
  sampleWorkspaceRules,
} from "../../testing/samples";
import { settingsRoutes } from "../../testing/settingsRoutes";
import { withApi } from "../../testing/StoryProviders";
import { RuleEditorDialog } from "./RuleEditorDialog";
import type { Rule } from "./useRules";

const meta: Meta<typeof RuleEditorDialog> = {
  title: "features/RuleEditorDialog",
  component: RuleEditorDialog,
  args: { workspaceId: sampleWorkspace.id, open: true, onOpenChange: () => {} },
};
export default meta;

type Story = StoryObj<typeof RuleEditorDialog>;

const workspace = () => settingsRoutes().routes;
const withRoute = (routes: FakeRoutes, method: keyof FakeRoutes, path: string, route: FakeRoute) => ({
  ...routes,
  [method]: { ...routes[method], [path]: route },
});

const [priority, estimate] = sampleProperties;
const [, , doing] = sampleStatuses;
const [bug, ui] = sampleLabels;

// 条件とアクションの種類をひととおり使うルール
const everyKind: Rule = {
  ...sampleWorkspaceRules[0],
  name: "優先度が高いバグを進める",
  trigger: {
    kind: "task_updated",
    fields: ["labels", `property:${priority.id}`],
  },
  conditions: [
    { kind: "status", op: "neq", status: { category: "done" } },
    { kind: "label", op: "contains", labelId: bug.id },
    {
      kind: "property",
      op: "eq",
      propertyId: priority.id,
      value: priority.options[0].id,
    },
    { kind: "property", op: "gt", propertyId: estimate.id, value: 3 },
    { kind: "is_subtask", subtask: false },
  ],
  actions: [
    { kind: "set_status", target: "self", status: { statusId: doing.id } },
    { kind: "add_label", target: "children", labelId: ui.id },
    {
      kind: "add_assignee",
      target: "self",
      assignee: { kind: "user", id: sampleMembers[0].principal.id },
    },
    {
      kind: "post_comment",
      target: "self",
      body: "優先度が高いので着手しました",
    },
  ],
};

// 新しいワークスペースのルール(名前が空なので保存できない)
export const 作成: Story = { decorators: [withApi(workspace())] };

// 既定のルール 3 を開く
export const 編集: Story = {
  args: { rule: sampleWorkspaceRules[0] },
  decorators: [withApi(workspace())],
};

export const 条件とアクションの種類: Story = {
  args: { rule: everyKind },
  decorators: [withApi(workspace())],
};

// 消えたラベルを使うルール: ラベルの欄が空になり、選び直せる
export const 壊れたルール: Story = {
  args: { rule: sampleWorkspaceRules[1] },
  decorators: [withApi(workspace())],
};

// プロジェクトのルール: そのプロジェクトで使うプロパティ(優先度・見積もり・専用の「対象の画面」)だけを選べる
export const プロジェクトのルール: Story = {
  args: { projectId: sampleProject.id, rule: sampleProjectRules[0] },
  decorators: [withApi(projectRoutes())],
};

// 保存を押すとサーバの 400 の文を出し、閉じない
export const 保存の失敗: Story = {
  args: { rule: sampleWorkspaceRules[0] },
  decorators: [
    withApi(
      withRoute(workspace(), "PATCH", "/api/workspaces/{workspaceId}/rules/{ruleId}", () => {
        throw new ApiError(400, "validation", "a set_status action cannot use a duplicate status");
      }),
    ),
  ],
};

export const 読み込み中: Story = {
  decorators: [withApi(withRoute(workspace(), "GET", "/api/workspaces/{workspaceId}/statuses", pendingRoute))],
};

export const 読み込み失敗: Story = {
  decorators: [withApi(withRoute(workspace(), "GET", "/api/workspaces/{workspaceId}/properties", failingRoute))],
};
