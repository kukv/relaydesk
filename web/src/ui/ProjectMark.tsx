// プロジェクトの印(表の ID の前の小さな四角)。Project に色が無い(API)ので中立の色で出す。
// 隣にプロジェクトの名前かキーを文字で出す前提で、読み上げない
// 印の大きさ(size-2 = 8px)と、ID との間の gap(gap-1.5 = 6px)。表の ID 列の幅が使う
export const PROJECT_MARK_PX = 8;
export const PROJECT_MARK_GAP_PX = 6;

export function ProjectMark() {
  return <span aria-hidden="true" data-project-mark="" className="inline-block size-2 shrink-0 rounded-chip bg-ink-sub" />;
}
