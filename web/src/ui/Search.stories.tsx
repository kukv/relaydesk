import type { Meta, StoryObj } from "@storybook/react-vite";
import { MessageSquare, SquareCheck } from "lucide-react";
import { Dialog } from "./Dialog";
import { Kbd } from "./Kbd";
import {
  Highlight,
  SearchField,
  SearchGroup,
  SearchHint,
  SearchMessage,
  SearchResultLink,
  SearchResults,
} from "./Search";

const meta: Meta = { title: "ui/Search" };
export default meta;

const taskIcon = <SquareCheck aria-hidden="true" className="size-4" strokeWidth={1.8} />;
const commentIcon = <MessageSquare aria-hidden="true" className="size-4" strokeWidth={1.8} />;
const noop = () => {};
const hints = (
  <>
    <SearchHint keys={["↑", "↓"]} label="選ぶ" />
    <SearchHint keys={["↵"]} label="開く" />
    <SearchHint keys={["Esc"]} label="閉じる" />
  </>
);

// 見本 A-search の並び(Dialog の palette に入れた状態)。2 行目以降は選んでいない行
export const 結果: StoryObj = {
  render: () => (
    <Dialog open onOpenChange={noop} title="検索" variant="palette" footer={hints}>
      <SearchField label="タスクとコメントを検索" value="添付" onChange={noop} trailing={<Kbd>Esc</Kbd>} />
      <div className="flex flex-col p-1.5">
        <SearchResults id="story-results" label="検索結果">
        <SearchGroup label="タスク" count={2}>
          <SearchResultLink href="#" active icon={taskIcon} onClick={noop}>
            <span className="w-14 text-xs text-ink-sub">WEB-7</span>
            <span className="flex-1 font-medium">
              <Highlight parts={[{ text: "添付", match: true }, { text: "ファイルのプレビュー", match: false }]} />
            </span>
          </SearchResultLink>
          <SearchResultLink href="#" active={false} icon={taskIcon} onClick={noop}>
            <span className="w-14 text-xs text-ink-sub">WEB-8</span>
            <span className="flex-1 font-medium">
              <Highlight parts={[{ text: "添付", match: true }, { text: "の保存先", match: false }]} />
            </span>
          </SearchResultLink>
        </SearchGroup>
        <SearchGroup label="コメント" count={1}>
          <SearchResultLink href="#" active={false} icon={commentIcon} onClick={noop}>
            <span className="flex flex-col">
              <Highlight
                parts={[
                  { text: "…画像と PDF は", match: false },
                  { text: "添付", match: true },
                  { text: "の一覧から開かずに確認したい…", match: false },
                ]}
              />
              <span className="text-2xs text-ink-sub">WEB-7 添付ファイルのプレビュー</span>
            </span>
          </SearchResultLink>
        </SearchGroup>
        </SearchResults>
      </div>
    </Dialog>
  ),
};

export const 文だけ: StoryObj = {
  render: () => (
    <Dialog open onOpenChange={noop} title="検索" variant="palette" footer={hints}>
      <SearchField label="タスクとコメントを検索" value="存在しない" onChange={noop} />
      <div className="p-1.5">
        <SearchMessage>一致するタスクとコメントはありません</SearchMessage>
      </div>
    </Dialog>
  ),
};
