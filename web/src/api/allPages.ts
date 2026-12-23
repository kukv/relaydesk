/** ページに分けた一覧(次のページのカーソルは X-Next-Cursor ヘッダ)を、続きが無くなるまで読んで 1 つの配列にする。 */
export async function readAllPages<T>(
  what: string,
  signal: AbortSignal,
  read: (cursor: string | undefined) => Promise<{ data?: T[]; response: Response }>,
): Promise<T[]> {
  const items: T[] = [];
  let cursor: string | undefined;
  do {
    const { data, response } = await read(cursor);
    if (data === undefined) {
      throw new Error(`empty ${what} response`);
    }
    // 打ち切られたら残りのページは読まない。
    signal.throwIfAborted();
    items.push(...data);
    cursor = response.headers.get("X-Next-Cursor") ?? undefined;
  } while (cursor !== undefined);
  return items;
}
