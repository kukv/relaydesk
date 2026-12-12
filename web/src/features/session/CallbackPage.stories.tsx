import type { Decorator, Meta, StoryObj } from "@storybook/react-vite";
import type { Auth } from "../../app/auth";
import { fakeApi } from "../../testing/fakeApi";
import { StoryProviders } from "../../testing/StoryProviders";
import { CallbackPage } from "./CallbackPage";

const meta: Meta<typeof CallbackPage> = {
  title: "features/CallbackPage",
  component: CallbackPage,
  args: { onSignedIn: () => {}, onBackToWelcome: () => {} },
};
export default meta;

function withHandleCallback(handleCallback: () => Promise<void>): Decorator[] {
  const auth = { handleCallback, getToken: () => Promise.resolve("story") } as unknown as Auth;
  return [
    (Story) => (
      <StoryProviders api={fakeApi({})} auth={auth}>
        <Story />
      </StoryProviders>
    ),
  ];
}

export const Processing: StoryObj<typeof CallbackPage> = {
  decorators: withHandleCallback(() => new Promise(() => {})),
};

export const Failed: StoryObj<typeof CallbackPage> = {
  decorators: withHandleCallback(() => Promise.reject(new Error("invalid state"))),
};
