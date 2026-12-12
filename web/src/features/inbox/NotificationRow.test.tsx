import { cleanup, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it } from "vitest";
import { sampleNotifications, sampleWorkspaceRules } from "../../testing/samples";
import { NotificationRow } from "./NotificationRow";

const [, , assigned] = sampleNotifications;
const [cancelRule] = sampleWorkspaceRules;
const noop = () => {};

function renderRow(props: Pick<ComponentProps<typeof NotificationRow>, "notification" | "actorName">) {
  render(
    <ul>
      <NotificationRow {...props} href="#" time="10:42" selected={false} onOpen={noop} onSetRead={noop} onSnooze={noop} />
    </ul>,
  );
  return screen.getByTitle(props.actorName);
}

afterEach(cleanup);

describe("NotificationRow", () => {
  it("行為者が人なら頭文字のアバターを出す", () => {
    const avatar = renderRow({ notification: assigned, actorName: "鈴木 一郎" });
    expect(avatar.textContent).toBe("鈴");
  });

  it("行為者がルールなら、人のアバターでなくルールの印を出す", () => {
    const name = `ルール「${cancelRule.name}」`;
    const avatar = renderRow({
      notification: { ...assigned, actor: { kind: "rule", ruleId: cancelRule.id } },
      actorName: name,
    });
    expect(avatar.textContent).toBe("");
    expect(avatar.querySelector("svg")).not.toBeNull();
    expect(screen.getByText(`${name} があなたを担当者にしました`)).toBeTruthy();
  });
});
