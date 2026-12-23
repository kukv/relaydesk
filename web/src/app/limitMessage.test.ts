import { describe, expect, it } from "vitest";
import { ApiError } from "../api/client";
import { limitMessage } from "./limitMessage";

const rejected = (message: string) => new ApiError(400, "validation", `validation: ${message}`);

describe("limitMessage", () => {
  it.each([
    ["a workspace can have at most 500 labels", "ラベルは 500 件までです"],
    ["a workspace can have at most 100 shared properties", "共通のプロパティはアーカイブ済みを含めて 100 件までです"],
    ["a project can have at most 100 project properties", "専用のプロパティはアーカイブ済みを含めて 100 件までです"],
    ["a property can have at most 100 options", "選択肢はアーカイブ済みを含めて 100 件までです"],
  ])("%s", (server, shown) => {
    expect(limitMessage(rejected(server))).toBe(shown);
  });

  it("上限でないエラーは扱わない", () => {
    expect(limitMessage(rejected("label name must be 1-50 characters"))).toBeUndefined();
    expect(limitMessage(new Error("at most 1 labels"))).toBeUndefined();
  });
});
