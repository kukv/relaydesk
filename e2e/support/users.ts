// E2E の利用者。sub は偽の IdP のログイン画面に入れる subject。
export type E2EUser = { sub: string; email: string; name: string };

// システム管理者(playwright.config.ts の BOOTSTRAP_ADMIN_SUBJECTS)。
export const alice: E2EUser = { sub: "alice", email: "alice@example.com", name: "Alice" };

export const bob: E2EUser = { sub: "bob", email: "bob@example.com", name: "Bob" };

// テストデータ(seed.sql)にいない利用者。初めてのログインで userinfo から作られることを確かめるのに使う。
// userinfo の name が無いとサーバはメールのローカル部(carol)を表示名にするので、名前はそれと違う値にする。
export const carol: E2EUser = { sub: "carol", email: "carol@example.com", name: "Carol Test" };
