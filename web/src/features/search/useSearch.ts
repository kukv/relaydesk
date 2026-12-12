import { useQuery, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useState } from "react";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";

export type SearchResult = components["schemas"]["SearchResult"];

// サーバと同じく前後の空白を除いて 1〜100 文字(文字数はコードポイントで数える。サーバは rune)
export const maxSearchLength = 100;
export const searchLength = (q: string) => [...q.trim()].length;

/**
 * ワークスペースのタスクとコメントを探す。打ち終えて 250ms たってから、前後の空白を除いて 1〜100 文字のときだけ送る。
 * term は今の結果がどのキーワードのものか(強調と「0 件」の判定に使う)。
 */
export function useSearch(workspaceId: string, q: string): { query: UseQueryResult<SearchResult>; term: string } {
  const { api } = useApp();
  const trimmed = q.trim();
  const [term, setTerm] = useState(trimmed);
  useEffect(() => {
    const timer = setTimeout(() => setTerm(trimmed), 250);
    return () => clearTimeout(timer);
  }, [trimmed]);
  const length = searchLength(term);
  const query = useQuery({
    queryKey: ["search", workspaceId, term],
    enabled: length >= 1 && length <= maxSearchLength,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/search", {
        params: { path: { workspaceId }, query: { q: term } },
      });
      if (data === undefined) throw new Error("empty search response");
      return data;
    },
  });
  return { query, term };
}
