import { useSyncExternalStore } from "react";

// 840px 未満(スマホ)。振る舞いを変えるときだけ使い、見た目だけの違いは min-[840px]: で書く
export const NARROW_QUERY = "(max-width: 839px)";

function subscribe(listener: () => void): () => void {
  const media = matchMedia(NARROW_QUERY);
  media.addEventListener("change", listener);
  return () => media.removeEventListener("change", listener);
}

export function useIsNarrow(): boolean {
  return useSyncExternalStore(subscribe, () => matchMedia(NARROW_QUERY).matches);
}
