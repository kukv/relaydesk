import type { Meta, StoryObj } from "@storybook/react-vite";
import { withApi } from "../../testing/StoryProviders";
import { WelcomePage } from "./WelcomePage";

const meta: Meta<typeof WelcomePage> = {
  title: "features/WelcomePage",
  component: WelcomePage,
  decorators: [withApi({})],
};
export default meta;

export const Default: StoryObj<typeof WelcomePage> = {};
