import { useState } from "react";
import { Avatar } from "../../ui/Avatar";
import { Picker } from "../../ui/Picker";
import type { Member } from "../workspace/useMembers";
import { assigneeChoices, assigneeName, toAssignees } from "./assignees";
import type { Task, Team } from "./view";

type Assignee = Task["assignees"][number];

/**
 * 担当者の Picker(一覧・詳細・作成ダイアログ)。開いている間は選んだ値を手元に持ち、選ぶたびに全体を知らせる。
 * 候補に無い今の担当者(ワークスペースを外れた人・Viewer)は選んだ状態で出し、外すことだけできる。
 */
export function AssigneePicker({
  initial,
  members,
  teams,
  onChange,
}: {
  initial: Assignee[];
  members: Member[];
  teams: Team[];
  onChange: (assignees: Assignee[]) => void;
}) {
  const choices = assigneeChoices(members, teams);
  const [keys, setKeys] = useState(() => initial.map((a) => a.id));
  const leftovers = initial
    .filter((a) => !choices.some((c) => c.key === a.id))
    .map((a) => ({ key: a.id, kind: a.kind, label: assigneeName(a, members, teams) }));
  return (
    <Picker
      items={[...choices, ...leftovers.filter((l) => keys.includes(l.key))]}
      getKey={(c) => c.key}
      getLabel={(c) => c.label}
      renderItem={(c) => (
        <>
          <Avatar kind={c.kind} name={c.label} size="sm" />
          {c.label}
        </>
      )}
      selected={keys}
      multiple
      onChange={(next) => {
        setKeys(next);
        onChange(toAssignees(next, choices, initial));
      }}
      placeholder="担当者を探す…"
    />
  );
}
