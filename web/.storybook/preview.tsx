import type { Preview } from "@storybook/react-vite";
import "@fontsource-variable/inter";
import "@fontsource-variable/noto-sans-jp";
import "../src/theme/index.css";

const preview: Preview = {
  parameters: {
    layout: "fullscreen",
    viewport: {
      options: {
        mobile: { name: "Mobile 390×844", styles: { width: "390px", height: "844px" } },
        desktop: { name: "Desktop 1280×800", styles: { width: "1280px", height: "800px" } },
      },
    },
  },
  globalTypes: {
    theme: {
      description: "テーマ",
      toolbar: {
        title: "テーマ",
        icon: "mirror",
        items: [
          { value: "light", title: "ライト" },
          { value: "dark", title: "ダーク" },
        ],
        dynamicTitle: true,
      },
    },
  },
  initialGlobals: {
    viewport: { value: "desktop", isRotated: false },
    theme: "light",
  },
  decorators: [
    (Story, context) => {
      // Radix のポータルは body の下に出るので、包む要素でなく <html> に付ける
      document.documentElement.dataset.theme = context.globals.theme as string;
      return <Story />;
    },
  ],
};

export default preview;
