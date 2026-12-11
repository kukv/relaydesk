import "@fontsource-variable/inter";
import "@fontsource-variable/noto-sans-jp";
import "./theme/index.css";

import { StrictMode } from "react";
import { createRoot } from "react-dom/client";

// 画面は後のタスクで組む。ここでは SPA の配信とビルドを通すための仮の画面だけを出す。
createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <p>relaydesk</p>
  </StrictMode>,
);
