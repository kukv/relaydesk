import type { Meta, StoryObj } from "@storybook/react-vite";
import { sampleWorkspace } from "../testing/samples";
import { shellRoutes } from "../testing/shellRoutes";
import { withApi } from "../testing/StoryProviders";
import { BottomNav } from "./BottomNav";

const meta: Meta<typeof BottomNav> = {
  title: "app/BottomNav",
  component: BottomNav,
  args: {
    workspaceId: sampleWorkspace.id,
    pathname: `/w/${sampleWorkspace.id}/projects`,
    onNavigate: () => {},
    onSearch: () => {},
  },
  globals: { viewport: { value: "mobile", isRotated: false } },
  decorators: [withApi(shellRoutes())],
};
export default meta;

type Story = StoryObj<typeof BottomNav>;

export const Default: Story = {};
