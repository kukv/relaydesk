import type { Meta, StoryObj } from "@storybook/react-vite";
import { MentionChip } from "./Chip";
import { Prose } from "./Prose";

const meta: Meta<typeof Prose> = { title: "ui/Prose", component: Prose };
export default meta;

export const 通常: StoryObj<typeof Prose> = {
  render: () => (
    <div className="max-w-2xl bg-surface p-6">
      <Prose>
        <h2>見出し</h2>
        <p>
          本文の段落。<MentionChip name="鈴木 一郎" /> に確認をお願いする。<code>inline code</code> と{" "}
          <a href="https://example.com">リンク</a>。
        </p>
        <ul>
          <li>箇条書き</li>
          <li>
            <input type="checkbox" checked disabled aria-label="済み" /> チェックリスト
          </li>
        </ul>
        <blockquote>引用</blockquote>
        <table>
          <thead>
            <tr>
              <th>項目</th>
              <th>値</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <td>見積もり</td>
              <td>5</td>
            </tr>
          </tbody>
        </table>
      </Prose>
    </div>
  ),
};
