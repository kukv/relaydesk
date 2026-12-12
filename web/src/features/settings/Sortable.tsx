import {
  DndContext,
  KeyboardSensor,
  PointerSensor,
  closestCenter,
  useSensor,
  useSensors,
  type Announcements,
  type UniqueIdentifier,
} from "@dnd-kit/core";
import { sortableKeyboardCoordinates, useSortable } from "@dnd-kit/sortable";
import type { ReactNode } from "react";
import { RowItem, SortHandle } from "../../ui/Settings";

// 設定の一覧の並べ替え(ステータス・プロパティ・選択肢)。マウス・タッチはつまみを掴んで動かし、
// キーボードはつまみで Space / Enter を押して掴み、上下の矢印で動かして置く。

/**
 * 並べ替えの枠。onDrop(activeId, overId) がドロップを受ける(送る中身は呼ぶ側の純粋な関数で作る)。
 * id は同じ画面に枠が複数あるとき(一覧と編集のダイアログ)に見分けるためのもの。
 */
export function SortableArea({
  id,
  nameOf,
  onDrop,
  children,
}: {
  id: string;
  nameOf: (id: string) => string;
  onDrop: (activeId: string, overId: string) => void;
  children: ReactNode;
}) {
  const sensors = useSensors(
    useSensor(PointerSensor, { activationConstraint: { distance: 5 } }),
    useSensor(KeyboardSensor, { coordinateGetter: sortableKeyboardCoordinates }),
  );
  const name = (x: UniqueIdentifier) => nameOf(String(x));
  const announcements: Announcements = {
    onDragStart: ({ active }) => `${name(active.id)} を掴みました`,
    onDragOver: ({ active, over }) => (over ? `${name(active.id)} を ${name(over.id)} の位置へ動かしました` : undefined),
    onDragEnd: ({ active, over }) =>
      over ? `${name(active.id)} を ${name(over.id)} の位置に置きました` : `${name(active.id)} を元の位置に戻しました`,
    onDragCancel: ({ active }) => `${name(active.id)} の並べ替えをやめました`,
  };
  return (
    <DndContext
      id={id}
      sensors={sensors}
      collisionDetection={closestCenter}
      accessibility={{
        announcements,
        screenReaderInstructions: {
          draggable: "Space か Enter で掴み、上下の矢印で動かして、もう一度 Space か Enter で置きます。Esc でやめます",
        },
      }}
      onDragEnd={({ active, over }) => {
        if (over !== null) onDrop(String(active.id), String(over.id));
      }}
    >
      {children}
    </DndContext>
  );
}

/** 並べ替えられる行。sortable が false のときはつまみを出さない(権限が無い・並べ替えの API が無い)。 */
export function SortableRow({
  id,
  name,
  sortable,
  children,
}: {
  id: string;
  name: string;
  sortable: boolean;
  children: ReactNode;
}) {
  const { attributes, listeners, setNodeRef, setActivatorNodeRef, transform, transition, isDragging } = useSortable({
    id,
    disabled: !sortable,
  });
  return (
    <RowItem
      ref={setNodeRef}
      dragging={isDragging}
      style={transform ? { transform: `translate3d(0, ${Math.round(transform.y)}px, 0)`, transition } : undefined}
    >
      {sortable && (
        <SortHandle ref={setActivatorNodeRef} label={`${name} を並べ替え`} {...attributes} {...listeners} />
      )}
      {children}
    </RowItem>
  );
}
