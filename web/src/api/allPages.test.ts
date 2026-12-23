import { describe, expect, it, vi } from "vitest";
import { readAllPages } from "./allPages";

const page = (data: number[], next?: string) => ({
  data,
  response: new Response(null, { headers: next === undefined ? {} : { "X-Next-Cursor": next } }),
});

describe("readAllPages", () => {
  it("打ち切られたら残りのページを読まない", async () => {
    const abort = new AbortController();
    const read = vi.fn(async () => {
      abort.abort();
      return page([1], "next");
    });
    await expect(readAllPages("items", abort.signal, read)).rejects.toThrow(
      expect.objectContaining({ name: "AbortError" }),
    );
    expect(read).toHaveBeenCalledTimes(1);
  });
});
