import { useSyncExternalStore } from "react";

export type NoticeAction = { label: string; onAction: () => void };
export type Notice = { id: number; message: string; action?: NoticeAction };

// 画面遷移をまたいで見せたい通知を持つ、アプリ全体で 1 つのストア。
let current: Notice | null = null;
let nextId = 1;
const listeners = new Set<() => void>();

function emit(next: Notice | null): void {
  current = next;
  listeners.forEach((listener) => listener());
}

// 同じ文言を続けて出しても出し直せるよう、出すたびに id を変える
export function showNotice(message: string, action?: NoticeAction): void {
  emit({ id: nextId++, message, action });
}

export function clearNotice(): void {
  emit(null);
}

function subscribe(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function useNotice(): Notice | null {
  return useSyncExternalStore(subscribe, () => current);
}
