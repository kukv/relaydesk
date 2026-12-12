import type { Meta, StoryObj } from "@storybook/react-vite";
import { RouterProvider, createMemoryHistory, createRootRoute, createRouter } from "@tanstack/react-router";
import { useState } from "react";
import { sampleWorkspace } from "../testing/samples";
import { shellRoutes } from "../testing/shellRoutes";
import { withApi } from "../testing/StoryProviders";
import { Shell } from "./Shell";

// Shell は経路(今の画面・遷移)を router から読むので、Story だけの小さな router で包む
function ShellInRouter() {
  const [router] = useState(() =>
    createRouter({
      routeTree: createRootRoute({
        component: () => (
          <Shell workspaceId={sampleWorkspace.id}>
            <div className="p-6">
              <h1 className="m-0 text-lg font-semibold">Inbox</h1>
            </div>
          </Shell>
        ),
      }),
      history: createMemoryHistory({ initialEntries: [`/w/${sampleWorkspace.id}/inbox`] }),
    }),
  );
  return <RouterProvider router={router} />;
}

const meta: Meta<typeof ShellInRouter> = {
  title: "app/Shell",
  component: ShellInRouter,
  decorators: [withApi(shellRoutes())],
};
export default meta;

type Story = StoryObj<typeof ShellInRouter>;

export const Desktop: Story = {};

// 840px 未満は下部メニュー
export const Mobile: Story = { globals: { viewport: { value: "mobile", isRotated: false } } };
