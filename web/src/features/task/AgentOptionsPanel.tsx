import { useId } from "react";
import { Badge } from "../../ui/Badge";
import { Button } from "../../ui/Button";
import { Select } from "../../ui/Select";
import { efforts, modeLabels, models, modes, type AgentOptionRow } from "./agentOptions";

// コメントの入力欄の設定欄: メンションしたエージェントごとに、この依頼だけのモデル・effort・モードを選ぶ。
// 既定から変えた行には「変更」の印と「既定に戻す」、実行中の run があるエージェントの行はその run の値で変えられない

type Values = Pick<AgentOptionRow, "model" | "effort" | "mode">;

const modelOptions = models.map((m) => ({ value: m, label: m }));
const effortOptions = efforts.map((e) => ({ value: e, label: e }));
const modeOptions = modes.map((m) => ({ value: m, label: modeLabels[m] }));

export function AgentOptionsPanel({
  rows,
  onChange,
  onReset,
}: {
  rows: AgentOptionRow[];
  onChange: (agentId: string, patch: Partial<Values>) => void;
  onReset: (agentId: string) => void;
}) {
  const id = useId();
  if (rows.length === 0) return null;
  return (
    <div className="flex flex-col gap-2 border-t border-line-soft px-3 py-2">
      {rows.map((row) => (
        <div key={row.agentId} role="group" aria-label={`@${row.name} の設定`} className="flex flex-col gap-1">
          <div className="flex flex-wrap items-end gap-2">
            <span className="flex h-8 max-w-40 items-center truncate text-xs font-semibold text-ink">@{row.name}</span>
            <div className="w-44">
              <Select
                label="モデル"
                value={row.model}
                options={modelOptions}
                disabled={row.locked || row.loading}
                describedBy={row.locked ? `${id}-${row.agentId}-locked` : undefined}
                onValueChange={(v) => onChange(row.agentId, { model: v as Values["model"] })}
              />
            </div>
            <div className="w-24">
              <Select
                label="effort"
                value={row.effort}
                options={effortOptions}
                disabled={row.locked || row.loading}
                describedBy={row.locked ? `${id}-${row.agentId}-locked` : undefined}
                onValueChange={(v) => onChange(row.agentId, { effort: v as Values["effort"] })}
              />
            </div>
            <div className="w-28">
              <Select
                label="モード"
                value={row.mode}
                options={modeOptions}
                disabled={row.locked || row.loading}
                describedBy={row.locked ? `${id}-${row.agentId}-locked` : undefined}
                onValueChange={(v) => onChange(row.agentId, { mode: v as Values["mode"] })}
              />
            </div>
            {row.changed && (
              <span className="flex h-8 items-center gap-1.5">
                <Badge tone="neutral">変更</Badge>
                <Button variant="ghost" size="sm" onClick={() => onReset(row.agentId)}>
                  既定に戻す
                </Button>
              </span>
            )}
            {row.locked && (
              <span id={`${id}-${row.agentId}-locked`} className="flex h-8 items-center text-2xs text-ink-sub">
                実行中のため変えられない
              </span>
            )}
          </div>
          {row.mode === "review" && (
            <p className="m-0 text-2xs text-ink-sub">
              レビュー: エージェントがこのタスクで出した PR を読み、GitHub に指摘を書く。コードは変えない。
            </p>
          )}
          {row.mode === "explore" && (
            <p className="m-0 text-2xs text-ink-sub">
              Explore: コードを扱う道具を渡さないので、PR は作らずコメントで答えて終わる。
            </p>
          )}
        </div>
      ))}
    </div>
  );
}
