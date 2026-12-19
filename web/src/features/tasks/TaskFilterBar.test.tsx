import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { mockMatchMedia } from "../../testing/matchMedia";
import {
  sampleLabels,
  sampleMembers,
  sampleMilestones,
  sampleProperties,
  sampleServiceAccount,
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

afterEach(() => {
  cleanup();
  mockMatchMedia(false);
});

describe("TaskFilterBar", () => {
  it("表示切り替えで選んだ表示を返す", async () => {
    const { onChange, state, user } = setup();
    const views = screen.getByRole("radiogroup", { name: "表示" });
    await user.click(within(views).getByRole("radio", { name: "ボード" }));
    expect(onChange).toHaveBeenCalledWith({ ...state, view: "board" });
  });

  it("絞り込みの条件をチップで出し、外すとその条件を消す", async () => {
    const { onChange, state, user } = setup({ filter: { statusIds: [doing.id], due: "overdue" } });
    expect(screen.getByText("ステータス: In Progress")).toBeTruthy();
    expect(screen.getByText("期限: 期限切れ")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "ステータスの絞り込みを外す" }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { due: "overdue" } });
  });

  it("「+ 絞り込み」で項目と値を選ぶと条件を足す。アーカイブした選択肢は選べない", async () => {
    const { onChange, state, user } = setup();
    await user.click(screen.getByRole("button", { name: "絞り込み" }));
    const dialog = screen.getByRole("dialog", { name: "絞り込み" });
    await user.click(within(dialog).getByRole("button", { name: "優先度" }));
    expect(screen.queryByRole("option", { name: onHold.name })).toBeNull();
    await user.click(screen.getByRole("option", { name: high.name }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { properties: { [priority.id]: [high.id] } } });
  });

  it("アーカイブした選択肢での絞り込みは「削除された選択肢」と出す", () => {
    setup({ filter: { properties: { [priority.id]: [onHold.id] } } });
    expect(screen.getByText("優先度: 削除された選択肢")).toBeTruthy();
  });

  it("人のプロパティの絞り込みの候補にサービスアカウントを出さない。前から入れていた値は名前で出す", async () => {
    const person = { ...priority, id: "person", name: "レビュー担当", type: "person" as const, options: [] };
    const withAccount = { ...defs, members: [...sampleMembers, sampleServiceAccount], properties: [person] };
    const onChange = vi.fn<(next: ViewState) => void>();
    const filtered = { ...defaultViewState, filter: { properties: { [person.id]: [sampleServiceAccount.principal.id] } } };
    const { unmount } = render(<TaskFilterBar state={filtered} defs={withAccount} onChange={onChange} />);
    expect(screen.getByText(`レビュー担当: ${sampleServiceAccount.displayName}`)).toBeTruthy();
    unmount();

    render(<TaskFilterBar state={defaultViewState} defs={withAccount} onChange={onChange} />);
    const user = userEvent.setup();
    await user.click(screen.getByRole("button", { name: "絞り込み" }));
    await user.click(within(screen.getByRole("dialog", { name: "絞り込み" })).getByRole("button", { name: "レビュー担当" }));
    expect(screen.getByRole("option", { name: sampleMembers[0].displayName })).toBeTruthy();
    expect(screen.queryByRole("option", { name: sampleServiceAccount.displayName })).toBeNull();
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

describe("TaskFilterBar のサブタスクのスイッチ", () => {
  it("既定ではオンで、オフにすると hideSubtasks を立てる", async () => {
    const { onChange, state, user } = setup();
    const sw = screen.getByRole("switch", { name: "サブタスクを表示" });
    expect(sw.getAttribute("aria-checked")).toBe("true");
    await user.click(sw);
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { hideSubtasks: true } });
  });

  it("隠している状態ではオフで、オンに戻すとキーごと消す", async () => {
    const { onChange, state, user } = setup({ filter: { hideSubtasks: true, due: "overdue" } });
    const sw = screen.getByRole("switch", { name: "サブタスクを表示" });
    expect(sw.getAttribute("aria-checked")).toBe("false");
    await user.click(sw);
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { due: "overdue" } });
  });

  it("スマホの幅ではダイアログの中にある", async () => {
    mockMatchMedia(true);
    const { onChange, state, user } = setup();
    await user.click(screen.getByRole("button", { name: "絞り込みと表示" }));
    const dialog = within(await screen.findByRole("dialog", { name: "絞り込みと表示" }));
    await user.click(dialog.getByRole("switch", { name: "サブタスクを表示" }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { hideSubtasks: true } });
  });
});

describe("TaskFilterBar(スマホの幅)", () => {
  it("サブタスクを隠していると、ダイアログの外のボタンの件数に 1 件として数える", () => {
    mockMatchMedia(true);
    setup({ filter: { hideSubtasks: true } });
    expect(screen.getByRole("button", { name: "絞り込みと表示(絞り込み 1 件)" })).toBeTruthy();
  });

  it("表示切り替えと「絞り込みと表示」のボタンだけを並べ、グループ・並べ替えはダイアログに入れる", async () => {
    mockMatchMedia(true);
    setup({ filter: { statusIds: [doing.id] } });
    expect(screen.getByRole("radiogroup", { name: "表示" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^グループ:/ })).toBeNull();
    // 今の絞り込みはチップでも見えて、外せる
    expect(screen.getByText("ステータス: In Progress")).toBeTruthy();
    await userEvent.click(screen.getByRole("button", { name: "絞り込みと表示(絞り込み 1 件)" }));
    const dialog = within(await screen.findByRole("dialog", { name: "絞り込みと表示" }));
    expect(dialog.getByRole("button", { name: "グループ: ステータス分類" })).toBeTruthy();
    expect(dialog.getByRole("button", { name: /^並べ替え:/ })).toBeTruthy();
  });

  it("ダイアログの「+ 絞り込み」で項目と値を選ぶと条件を足す", async () => {
    mockMatchMedia(true);
    const { onChange, state, user } = setup();
    await user.click(screen.getByRole("button", { name: "絞り込みと表示" }));
    const dialog = within(await screen.findByRole("dialog", { name: "絞り込みと表示" }));
    await user.click(dialog.getByRole("button", { name: "絞り込み" }));
    const popover = screen.getByRole("dialog", { name: "絞り込み" });
    await user.click(within(popover).getByRole("button", { name: "優先度" }));
    await user.click(screen.getByRole("option", { name: high.name }));
    expect(onChange).toHaveBeenCalledWith({ ...state, filter: { properties: { [priority.id]: [high.id] } } });
  });
});

describe("TaskFilterBar のメニューの項目", () => {
  it("プロパティの名前が既定の項目(ステータス)と同じでも、両方を出し React の key が重ならない", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const sameName = { ...priority, id: "same-name", name: "ステータス" };
    const onChange = vi.fn<(next: ViewState) => void>();
    const state = { ...defaultViewState, view: "board" as const };
    render(<TaskFilterBar state={state} defs={{ ...defs, properties: [sameName] }} onChange={onChange} />);
    await userEvent.setup().click(screen.getByRole("button", { name: "列: ステータス" }));
    expect(screen.getAllByRole("menuitemcheckbox", { name: "ステータス" })).toHaveLength(2);
    expect(error.mock.calls.some((args) => String(args[0]).includes("same key"))).toBe(false);
    error.mockRestore();
  });
});
