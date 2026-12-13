import type { Meta, StoryObj } from "@storybook/react-vite";
import { AccountDisabledPage } from "./AccountDisabledPage";

const meta: Meta<typeof AccountDisabledPage> = {
  title: "features/AccountDisabledPage",
  component: AccountDisabledPage,
  args: { onSignOut: () => {} },
};
export default meta;

export const Default: StoryObj<typeof AccountDisabledPage> = {};
