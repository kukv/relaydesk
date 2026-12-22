// E2E の利用者(固定の 2 人)。sub は偽の IdP のログイン画面に入れる subject。
export type E2EUser = { sub: string; email: string; name: string };

// システム管理者(playwright.config.ts の BOOTSTRAP_ADMIN_SUBJECTS)。
export const alice: E2EUser = { sub: "alice", email: "alice@example.com", name: "Alice" };

export const bob: E2EUser = { sub: "bob", email: "bob@example.com", name: "Bob" };
