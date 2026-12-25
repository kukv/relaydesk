import { useMutation, useQuery, useQueryClient, type UseQueryResult } from "@tanstack/react-query";
import { useEffect, useLayoutEffect, useRef, useState, type ClipboardEvent, type DragEvent, type RefObject } from "react";
import { ApiError, type Api } from "../../api/client";
import type { components } from "../../api/schema.gen";
import { useApp } from "../../app/AppProviders";
import { showNotice } from "../../app/notice";

// タスクの添付。本文とコメントの Markdown は attachment:<ID> で指し、表示のたびに 5 分有効の download-url を取る

export type Attachment = components["schemas"]["Attachment"];

/** 1 つの添付の上限(サーバの attachment.MaxBytes と同じ 10 MiB)。超えるものは送る前に止める。 */
export const maxAttachmentBytes = 10 * 1024 * 1024;

export const tooLargeMessage = "10MB までのファイルを選んでください";

// 空のファイルはサーバが英語の 400 で断るので、送る前に止める
export const emptyFileMessage = "空のファイルは添付できません。中身のあるファイルを選んでください";

/** ブラウザでそのまま開く画像か(サーバの IsInlineImage と同じ。SVG は除く)。contentType はパラメータを含みうる。 */
export function isInlineImage(contentType: string): boolean {
  const type = contentType.split(";")[0].trim().toLowerCase();
  return ["image/png", "image/jpeg", "image/gif", "image/webp"].includes(type);
}

/** 本文・コメントに差し込む Markdown。画像は `![name](attachment:<ID>)`、他は `[name](attachment:<ID>)`。 */
export function attachmentMarkdown(a: Attachment): string {
  // 名前の \ [ ] はリンクの文字を閉じてしまうので逃がす
  const name = a.fileName.replace(/[\\[\]]/g, (c) => `\\${c}`);
  const link = `[${name}](attachment:${a.id})`;
  return isInlineImage(a.contentType) ? `!${link}` : link;
}

/** text の start〜end を snippet に置き換え、caret を差し込んだものの後ろに置く。 */
export function insertAt(text: string, start: number, end: number, snippet: string): { text: string; caret: number } {
  return { text: text.slice(0, start) + snippet + text.slice(end), caret: start + snippet.length };
}

/** バイト数の表示(1.2 MB・340 KB・12 B)。 */
export function sizeText(bytes: number): string {
  if (bytes >= 1024 * 1024) return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

function required<T>(data: T | undefined, what: string): T {
  if (data === undefined) {
    throw new Error(`empty ${what} response`);
  }
  return data;
}

/** タスクの添付(アップロードの古い順)。キー `["attachments", ws, taskId]`(SSE の task.changed が無効化する)。 */
export function useAttachments(workspaceId: string, taskId: string): UseQueryResult<Attachment[]> {
  const { api } = useApp();
  return useQuery({
    queryKey: ["attachments", workspaceId, taskId],
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/tasks/{taskId}/attachments", {
        params: { path: { workspaceId, taskId } },
      });
      return required(data, "attachments");
    },
  });
}

function uploadFailedMessage(error: unknown): string {
  // 400(大きすぎる・形式の誤り)はサーバの文言をそのまま添える
  if (error instanceof ApiError && error.status === 400) return `ファイルを添付できませんでした(${error.message})`;
  if (error instanceof ApiError && error.status === 403) return "このタスクに添付する権限がありません";
  if (error instanceof ApiError && error.status === 404) return "このタスクは見られなくなりました";
  return "ファイルを添付できませんでした。時間をおいてもう一度試してください";
}

// 送る前に止めたファイル。message が利用者に出す文言
class RejectedFileError extends Error {}

// 429(アップロードの混雑)を送り直す回数。待ち時間は 1・2・4・8・16 秒で、合わせて約 30 秒
const maxBusyRetries = 5;

/**
 * ファイルをタスクに添付する(multipart)。10MB を超えるものは送らずに文言を出して reject する。
 * サーバは 1 人のアップロードを同時に 1 件しか受けないので、ほかの入力欄から足したものも含めて 1 件ずつ送り、
 * それでも(ほかのタブや利用者と重なって)429 なら待って送り直す。
 * 失敗の通知はこの hook が出す。成功で添付の一覧と履歴を取り直す。
 */
export function useUploadAttachment(workspaceId: string, taskId: string): (file: File) => Promise<Attachment> {
  const { api } = useApp();
  const queryClient = useQueryClient();
  const upload = useMutation({
    scope: { id: "attachment-upload" },
    retry: (count, error) => error instanceof ApiError && error.status === 429 && count < maxBusyRetries,
    retryDelay: (count) => 1000 * 2 ** count,
    mutationFn: async (file: File) => {
      if (file.size > maxAttachmentBytes) throw new RejectedFileError(tooLargeMessage);
      if (file.size === 0) throw new RejectedFileError(emptyFileMessage);
      const { data } = await api.POST("/api/workspaces/{workspaceId}/tasks/{taskId}/attachments", {
        params: { path: { workspaceId, taskId } },
        // 型の上は string だが、FormData にして送る(Content-Type と境界はブラウザが付ける)
        body: { file: file as unknown as string },
        bodySerializer: () => {
          const form = new FormData();
          form.append("file", file, file.name);
          return form;
        },
      });
      return required(data, "attachment");
    },
    onSuccess: () => {
      void queryClient.invalidateQueries({ queryKey: ["attachments", workspaceId, taskId] });
      void queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, taskId] });
    },
    onError: (error) => showNotice(error instanceof RejectedFileError ? error.message : uploadFailedMessage(error)),
  });
  return upload.mutateAsync;
}

/** 添付を消す(一覧の削除。送信とは別の mutation)。 */
export function useDeleteAttachment(workspaceId: string, taskId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: async (attachmentId: string) => {
      await api.DELETE("/api/workspaces/{workspaceId}/attachments/{attachmentId}", {
        params: { path: { workspaceId, attachmentId } },
      });
      return attachmentId;
    },
    onSuccess: (attachmentId) => {
      queryClient.removeQueries({ queryKey: downloadUrlKey(workspaceId, attachmentId) });
      void queryClient.invalidateQueries({ queryKey: ["attachments", workspaceId, taskId] });
      void queryClient.invalidateQueries({ queryKey: ["activities", workspaceId, taskId] });
    },
    onError: (error) => {
      if (error instanceof ApiError && error.status === 403) showNotice("この添付を削除する権限がありません");
      else showNotice("添付を削除できませんでした。時間をおいてもう一度試してください");
    },
  });
}

const downloadUrlKey = (workspaceId: string, attachmentId: string) => ["attachment-url", workspaceId, attachmentId];

// 画像の表示(useQuery)とリンクのクリック(fetchQuery)で同じ取り方を使う。URL は 5 分で切れるので 4 分で古いとみなす
export function downloadUrlOptions(api: Api, workspaceId: string, attachmentId: string) {
  return {
    queryKey: downloadUrlKey(workspaceId, attachmentId),
    staleTime: 4 * 60 * 1000,
    // 消された添付(404)を指す本文もありうるので、繰り返さず名前だけを出す
    retry: false,
    queryFn: async () => {
      const { data } = await api.GET("/api/workspaces/{workspaceId}/attachments/{attachmentId}/download-url", {
        params: { path: { workspaceId, attachmentId } },
      });
      return required(data, "download url").url;
    },
  };
}

/** 添付を取得する URL。キー `["attachment-url", ws, attachmentId]`。5 分の期限より前(4 分)に取り直す。 */
export function useDownloadUrl(workspaceId: string, attachmentId: string): UseQueryResult<string> {
  const { api } = useApp();
  return useQuery(downloadUrlOptions(api, workspaceId, attachmentId));
}

/**
 * クリックしたときに URL を取って開く(取れなければ通知)。クリックの処理の中で呼ぶこと。
 * URL を待ってから開くとポップアップとして止められうるので、先に空のウィンドウを開き(opener は切る)、
 * URL が取れたら移す。取れなければ閉じる。
 */
export function useOpenAttachment(workspaceId: string) {
  const { api } = useApp();
  const queryClient = useQueryClient();
  return (attachmentId: string) => {
    const win = window.open("about:blank", "_blank");
    if (win !== null) win.opener = null;
    return queryClient.fetchQuery(downloadUrlOptions(api, workspaceId, attachmentId)).then(
      (url) => {
        if (win === null) window.open(url, "_blank", "noopener,noreferrer");
        else win.location.href = url;
      },
      (error: unknown) => {
        win?.close();
        showNotice(
          error instanceof ApiError && error.status === 404
            ? "この添付は削除されたか、見られなくなりました"
            : "添付を開けませんでした。時間をおいてもう一度試してください",
        );
      },
    );
  };
}

/**
 * 入力欄にファイルを添付する口(選ぶ・貼り付ける・ドロップする)。1 つずつ送り、送れたら
 * その時点の caret の位置に attachmentMarkdown を差し込む(送る間に打った文字は消さない)。
 * setText は関数で受ける(送る間に変わった値に差し込む)。
 */
export function useAttachmentInput({
  workspaceId,
  taskId,
  areaRef,
  setText,
}: {
  workspaceId: string;
  taskId: string;
  areaRef: RefObject<HTMLTextAreaElement | null>;
  setText: (update: (prev: string) => string) => void;
}) {
  const upload = useUploadAttachment(workspaceId, taskId);
  const [uploading, setUploading] = useState(0);
  // 差し込んだものの後ろに置く caret。値を描き直すと caret が動くので、描き直した後に置く
  // (続けて送るファイルを前のものの後ろへ並べる)
  const nextCaret = useRef<number | null>(null);
  useLayoutEffect(() => {
    const el = areaRef.current;
    if (nextCaret.current === null || el === null) return;
    el.setSelectionRange(nextCaret.current, nextCaret.current);
    nextCaret.current = null;
  });

  const addFiles = async (files: File[]) => {
    for (const file of files) {
      setUploading((n) => n + 1);
      try {
        const a = await upload(file);
        // 差し込む位置は送り終えた時点の caret(入力欄を離れても selectionStart は残る)。無ければ末尾。
        // 前に差し込んだ後の caret をまだ置いていなければ(描き直す前に続けて送り終えた)、その位置に続ける。
        // 更新の関数は二度呼ばれうるので、位置は外で決めて中では ref を書き換えない
        const el = areaRef.current;
        const snippet = attachmentMarkdown(a);
        const start = nextCaret.current ?? el?.selectionStart ?? null;
        const end = nextCaret.current ?? el?.selectionEnd ?? null;
        nextCaret.current = start === null ? null : start + snippet.length;
        setText((prev) => {
          const from = Math.min(start ?? prev.length, prev.length);
          const to = Math.max(from, Math.min(end ?? prev.length, prev.length));
          return insertAt(prev, from, to, snippet).text;
        });
      } catch {
        // 通知は useUploadAttachment が出す。残りのファイルは続けて送る
      } finally {
        setUploading((n) => n - 1);
      }
    }
  };

  // 入力欄を少し外れて落としたファイルをブラウザが開いてページを離れ、入力中の文字を失わないよう、
  // この入口がある間は画面のどこでもファイルのドラッグの既定の動きを止める(文字のドラッグは止めない)
  useEffect(() => {
    const block = (e: globalThis.DragEvent) => {
      if (e.dataTransfer !== null && [...e.dataTransfer.types].includes("Files")) e.preventDefault();
    };
    document.addEventListener("dragover", block);
    document.addEventListener("drop", block);
    return () => {
      document.removeEventListener("dragover", block);
      document.removeEventListener("drop", block);
    };
  }, []);

  const hasFiles = (data: DataTransfer | null) => data !== null && data.files.length > 0;

  return {
    uploading: uploading > 0,
    addFiles: (files: File[]) => void addFiles(files),
    onPaste: (e: ClipboardEvent<HTMLTextAreaElement>) => {
      // 文字の貼り付けはそのまま。文字も持つもの(表計算・ワープロのコピー)は文字を優先し、ファイルだけのときに添付する
      if (!hasFiles(e.clipboardData) || [...e.clipboardData.types].includes("text/plain")) return;
      e.preventDefault();
      void addFiles([...e.clipboardData.files]);
    },
    onDragOver: (e: DragEvent<HTMLTextAreaElement>) => {
      // ファイルを落とせるようにする(既定ではブラウザがファイルを開いてしまう)
      if ([...e.dataTransfer.types].includes("Files")) e.preventDefault();
    },
    onDrop: (e: DragEvent<HTMLTextAreaElement>) => {
      if (!hasFiles(e.dataTransfer)) return;
      e.preventDefault();
      void addFiles([...e.dataTransfer.files]);
    },
  };
}
