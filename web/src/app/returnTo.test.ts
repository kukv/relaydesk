import { beforeEach, describe, expect, it } from "vitest";
import { rememberReturnTo, takeReturnTo } from "./returnTo";

beforeEach(() => sessionStorage.clear());

describe("takeReturnTo", () => {
  it.each(["/\\evil", "javascript:alert(1)", "https://evil.example/", "//evil"])("%s は / に落とす", (value) => {
    sessionStorage.setItem("relaydesk:returnTo", value);
    expect(takeReturnTo()).toBe("/");
  });

  it("SPA 内のパスはクエリ込みでそのまま返し、一度取り出したら消える", () => {
    rememberReturnTo("/oauth/consent?request=x");
    expect(takeReturnTo()).toBe("/oauth/consent?request=x");
    expect(takeReturnTo()).toBe("/");
  });

  it("/ を覚えようとすると、前に覚えた戻り先を消す", () => {
    rememberReturnTo("/oauth/consent?request=old");
    rememberReturnTo("/");
    expect(takeReturnTo()).toBe("/");
  });
});
