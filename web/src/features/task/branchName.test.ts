import { describe, expect, it } from "vitest";
import { branchName } from "./branchName";

describe("branchName", () => {
  it("英語のタイトルをスラッグにする", () => {
    expect(branchName("MDPJ-20", "Login screen rewrite")).toBe("mdpj-20-login-screen-rewrite");
  });

  it("英数字が無いタイトルはキーだけにする", () => {
    expect(branchName("MDPJ-20", "ログイン画面")).toBe("mdpj-20");
  });

  it("英数字以外の連なりを 1 つの - にする", () => {
    expect(branchName("MDPJ-20", "Fix ログイン bug!!")).toBe("mdpj-20-fix-bug");
  });

  it("前後の - と連続する - を除く", () => {
    expect(branchName("MDPJ-20", "--a__b--")).toBe("mdpj-20-a-b");
  });

  it("スラッグは 40 文字以下で、末尾が - にならない", () => {
    const title = "aaaaaaaaa bbbbbbbbb ccccccccc ddddddddd eeeeeeeee";
    const result = branchName("MDPJ-20", title);
    const slug = result.slice("mdpj-20-".length);
    expect(slug.length).toBeLessThanOrEqual(40);
    expect(slug.endsWith("-")).toBe(false);
    expect(slug).toBe("aaaaaaaaa-bbbbbbbbb-ccccccccc-ddddddddd");
  });
});
