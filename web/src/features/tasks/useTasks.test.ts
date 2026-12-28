import { describe, expect, it } from "vitest";
import { ApiError } from "../../api/client";
import { sampleStatuses } from "../../testing/samples";
import { statusChangePatch, updateFailedMessage } from "./useTasks";

const todo = sampleStatuses[1];
const duplicate = sampleStatuses[7];

describe("statusChangePatch", () => {
  it("重複扱いでないステータスは { statusId } だけ", () => {
    expect(statusChangePatch(todo)).toEqual({ statusId: todo.id });
  });

  it("重複扱いのステータスは重複元を付ける", () => {
    expect(statusChangePatch(duplicate, "t1")).toEqual({ statusId: duplicate.id, duplicateOf: "t1" });
  });

  it("重複扱いのステータスで重複元が無ければ投げる(サーバが 400 にする PATCH を作らない)", () => {
    expect(() => statusChangePatch(duplicate)).toThrow();
  });
});

describe("updateFailedMessage", () => {
  it("409 は、その重複元との関連がすでにあると知らせる", () => {
    expect(updateFailedMessage(new ApiError(409, "conflict", "relation exists"))).toBe("その重複元との関連はすでにあります");
  });
});
