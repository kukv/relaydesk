import type { Preview } from "@storybook/react-vite";
import "@fontsource-variable/inter";
import "@fontsource-variable/noto-sans-jp";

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
  initialGlobals: {
    viewport: { value: "desktop", isRotated: false },
  },
};

export default preview;
