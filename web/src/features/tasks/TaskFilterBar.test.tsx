import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProperties,
  sampleStatuses,
  sampleTeams,
} from "../../testing/samples";
import { TaskFilterBar, type FilterDefinitions } from "./TaskFilterBar";
import { defaultViewState, type ViewState } from "./view";

const [priority, estimate, archivedProperty] = sampleProperties;
const [high, , , onHold] = priority.options;
const doing = sampleStatuses[2];

const defs: FilterDefinitions = {
  statuses: sampleStatuses,
  members: sampleMembers,
  teams: sampleTeams,
  labels: sampleLabels,
  milestones: sampleMilestones,
  properties: [priority, estimate],
};

function setup(patch: Partial<ViewState> = {}, opts: { onCreate?: () => void } = {}) {
  const onChange = vi.fn<(next: ViewState) => void>();
  const state = { ...defaultViewState, ...patch };
  render(<TaskFilterBar state={state} defs={defs} onChange={onChange} onCreate={opts.onCreate} />);
  return { onChange, state, user: userEvent.setup() };
}

afterEach(cleanup);

describe("TaskFilterBar", () => {
  it("表示切り替えで選んだ表示を返す", async () => {
    const { onChange, state, user } = setup();
    const views = screen.getByRole("radiogroup", { name: "表示" });
    await user.click(within(views).getByRole("radio", { name: "ボード" }));
    expect(onChange).toHaveBeenCalledWith({ ...state, view: "board" });
  });

  it("絞り込みの条件をチップで出し、外すとその条件を消す", async () => {
    const { onChange, state, user } = setup({ filter: { statusIds: [doing.id], due: "overdue" } });
    expect(screen.getByText("ステータス: 実装中")).toBeTruthy();
    expect(screen.getByText("期限: 期限切れ")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "ステータスの絞り込みを外す" }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { due: "overdue" } });
  });

  it("「+ 絞り込み」で項目と値を選ぶと条件を足す。アーカイブした選択肢は選べない", async () => {
    const { onChange, state, user } = setup();
    await user.click(screen.getByRole("button", { name: "絞り込み" }));
    const dialog = screen.getByRole("dialog", { name: "絞り込み" });
    // プロジェクトで選んでいないプロパティは項目に出ない
    expect(within(dialog).queryByRole("button", { name: archivedProperty.name })).toBeNull();
    await user.click(within(dialog).getByRole("button", { name: "優先度" }));
    expect(screen.queryByRole("option", { name: onHold.name })).toBeNull();
    await user.click(screen.getByRole("option", { name: high.name }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { properties: { [priority.id]: [high.id] } } });
  });

  it("アーカイブした選択肢での絞り込みは「削除された選択肢」と出す", () => {
    setup({ filter: { properties: { [priority.id]: [onHold.id] } } });
    expect(screen.getByText("優先度: 削除された選択肢")).toBeTruthy();
  });

  it("選んでいないプロパティでのグループの指定は、既定のグループとして出す", () => {
    setup({ group: `property:${archivedProperty.id}` });
    expect(screen.getByRole("button", { name: "グループ: ステータス分類" })).toBeTruthy();
  });

  it("onCreate を渡したときだけ「新規タスク」を出す", async () => {
    setup();
    expect(screen.queryByRole("button", { name: "新規タスク" })).toBeNull();
    cleanup();
    const onCreate = vi.fn();
    const { user } = setup({}, { onCreate });
    await user.click(screen.getByRole("button", { name: "新規タスク" }));
    expect(onCreate).toHaveBeenCalled();
  });
});
