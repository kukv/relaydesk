// 他のテストや前の実行と混ざらない名前・文言
export function unique(prefix: string): string {
  return `${prefix} ${Date.now()}`;
}

// 他のテストや前の実行と混ざらないプロジェクトのキー(英大文字で始まる英大文字・数字 10 文字以内)
export function uniqueKey(): string {
  return `R${Date.now().toString(36).toUpperCase()}`;
}
