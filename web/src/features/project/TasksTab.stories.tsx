import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { failingRoute, pendingRoute } from "../../testing/fakeApi";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { defaultViewState, type ViewState } from "../tasks/view";
import { TasksTab } from "./TasksTab";

// 表示の状態を持って操作を試せるようにする(画面では URL の search が持つ)
function Demo({ initial = {} }: { initial?: Partial<ViewState> }) {
  const [state, setState] = useState<ViewState>({ ...defaultViewState, ...initial });
  return (
    <div className="bg-ground p-6">
      <TasksTab
        workspaceId={sampleWorkspace.id}
        projectId={sampleProject.id}
        state={state}
        onChangeState={setState}
        onOpenTask={() => {}}
      />
    </div>
  );
}

const meta: Meta<typeof Demo> = { title: "features/TasksTab", component: Demo };
export default meta;

type Story = StoryObj<typeof Demo>;

export const 通常: Story = { decorators: [withApi(projectRoutes())] };

export const 空: Story = { decorators: [withApi(projectRoutes({ tasks: [] }))] };

export const 読み込み中: Story = {
  decorators: [
    withApi({
      ...projectRoutes(),
      GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": pendingRoute },
    }),
  ],
};

export const 読み込み失敗: Story = {
  decorators: [
    withApi({
      ...projectRoutes(),
      GET: { ...projectRoutes().GET, "/api/workspaces/{workspaceId}/projects/{projectId}/tasks": failingRoute },
    }),
  ],
};

// viewer には「新規タスク」とステータス・担当者の変更を出さない
export const 閲覧のみ: Story = { decorators: [withApi(projectRoutes({ myRole: "viewer" }))] };

export const ボード: Story = { args: { initial: { view: "board" } }, decorators: [withApi(projectRoutes())] };

export const ガント: Story = { args: { initial: { view: "gantt" } }, decorators: [withApi(projectRoutes())] };

export const スマホ: Story = {
  decorators: [withApi(projectRoutes())],
  globals: { viewport: { value: "mobile", isRotated: false } },
};
