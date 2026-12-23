import { describe, expect, it } from "vitest";
import { fakeApi } from "./fakeApi";
import { sampleWorkspace } from "./samples";

describe("fakeApi", () => {
  it("定義したパスの戻り値をそのまま返す", async () => {
    const api = fakeApi({ GET: { "/api/workspaces": () => ({ data: [sampleWorkspace] }) } });
    expect(await api.GET("/api/workspaces")).toEqual({ data: [sampleWorkspace], response: expect.any(Response) });
  });

  it("未定義のパスは reject する", async () => {
    const api = fakeApi({});
    await expect(
      (api.GET as unknown as (path: string) => Promise<unknown>)("/api/x"),
    ).rejects.toThrow("fakeApi: GET /api/x is not defined");
  });
});
