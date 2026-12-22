// 他のテストや前の実行と混ざらない名前・文言
export function unique(prefix: string): string {
  return `${prefix} ${Date.now()}`;
}
