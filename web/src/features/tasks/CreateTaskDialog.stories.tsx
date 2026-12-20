import type { Meta, StoryObj } from "@storybook/react-vite";
import { projectRoutes } from "../../testing/projectRoutes";
import { sampleProject, sampleTasks, sampleWorkspace } from "../../testing/samples";
import { withApi } from "../../testing/StoryProviders";
import { CreateTaskDialog } from "./CreateTaskDialog";

const meta: Meta<typeof CreateTaskDialog> = {
  title: "features/CreateTaskDialog",
  component: CreateTaskDialog,
  args: {
    workspaceId: sampleWorkspace.id,
    projectId: sampleProject.id,
    open: true,
    onOpenChange: () => {},
    onOpenTask: () => {},
  },
  decorators: [withApi(projectRoutes())],
};
export default meta;

type Story = StoryObj<typeof CreateTaskDialog>;

export const 通常: Story = {};

export const 子タスク: Story = { args: { parentId: sampleTasks[1].id } };

// 作ったタスクを開く先が無いとき(「作成して開く」を出さない)
export const 開く先なし: Story = { args: { onOpenTask: undefined } };

// スマホ(840px 未満)は、タイトル・本文・ステータス・期限・担当者・ラベルを 1 列に並べる
export const スマホ: Story = { globals: { viewport: { value: "mobile", isRotated: false } } };
