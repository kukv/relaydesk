import { ApiError } from "../api/client";

// サーバの件数の上限の文言(英語)と、利用者に出す日本語。件数はサーバの文言から取る
const limits: [RegExp, (n: string) => string][] = [
  [/at most (\d+) labels/, (n) => `ラベルは ${n} 件までです`],
  [/at most (\d+) shared properties/, (n) => `共通のプロパティはアーカイブ済みを含めて ${n} 件までです`],
  [/at most (\d+) project properties/, (n) => `専用のプロパティはアーカイブ済みを含めて ${n} 件までです`],
  [/at most (\d+) options/, (n) => `選択肢はアーカイブ済みを含めて ${n} 件までです`],
];

/** 件数の上限で拒まれたエラーなら、その日本語の文を返す。ほかは undefined。 */
export function limitMessage(error: unknown): string | undefined {
  if (!(error instanceof ApiError) || error.status !== 400) return undefined;
  for (const [pattern, message] of limits) {
    const n = pattern.exec(error.message)?.[1];
    if (n !== undefined) return message(n);
  }
  return undefined;
}
