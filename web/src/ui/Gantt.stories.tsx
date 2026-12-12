import type { Meta, StoryObj } from "@storybook/react-vite";
import { Flag } from "lucide-react";
import {
  GanttBar,
  GanttBarLabel,
  GanttBody,
  GanttChart,
  GanttDiamond,
  GanttGroupName,
  GanttHandle,
  GanttRow,
  GanttScaleLabel,
  GanttTaskName,
  GanttUnsetFrame,
} from "./Gantt";

const meta: Meta<typeof GanttChart> = { title: "ui/Gantt", component: GanttChart };
export default meta;

// 1 日 16px・4 週の時間軸
const width = 16 * 28;
const columns = [0, 1, 2, 3].map((i) => ({ left: i * 112, label: `12/${7 + i * 7}` }));

export const 状態: StoryObj<typeof GanttChart> = {
  render: () => (
    <div className="bg-ground p-6">
      <GanttChart aria-label="ガント">
        <div className="w-max">
          <GanttRow variant="header" width={width} name="タスク">
            {columns.map((c) => (
              <GanttScaleLabel key={c.left} left={c.left} width={112}>
                {c.label}
              </GanttScaleLabel>
            ))}
          </GanttRow>
          <GanttBody lines={columns.map((c) => c.left)} today={{ left: 16 * 5, label: "12/12" }}>
            <GanttRow
              variant="group"
              width={width}
              name={<GanttGroupName icon={<Flag className="size-3.5" strokeWidth={2} />} label="α 版" detail="期限 12/20" />}
            >
              <GanttDiamond left={16 * 13 + 8} label="α 版の期限 12/20" />
            </GanttRow>
            <GanttRow variant="task" width={width} name={<GanttTaskName href="#" taskKey="WEB-2" title="期間のバー" />}>
              <GanttBar left={16} width={16 * 13} color="#2563eb" label="期間のバー" />
              <GanttBarLabel left={16 * 14 + 8}>12/8 – 12/20</GanttBarLabel>
            </GanttRow>
            <GanttRow variant="task" width={width} name={<GanttTaskName href="#" taskKey="WEB-3" title="つまみ(ドラッグ中)" />}>
              <GanttBar left={16 * 3} width={16 * 6} color="#d97706" label="つまみ(ドラッグ中)" draggable dragging />
              <GanttHandle left={16 * 3} color="#d97706" />
              <GanttHandle left={16 * 9} color="#d97706" />
            </GanttRow>
            <GanttRow variant="task" width={width} name={<GanttTaskName href="#" taskKey="WEB-4" title="1 日・期限切れ" />}>
              <GanttBar left={16 * 4} width={16} color="#64748b" />
              <GanttBarLabel left={16 * 5 + 8} overdue>
                期限切れ 12/11
              </GanttBarLabel>
            </GanttRow>
            <GanttRow variant="group" width={width} name={<GanttGroupName label="マイルストーンなし" />} />
            <GanttRow variant="task" width={width} name={<GanttTaskName href="#" taskKey="WEB-5" title="期間なし" />}>
              <GanttUnsetFrame left={16 * 5} draggable>
                ドラッグで期間を決める
              </GanttUnsetFrame>
            </GanttRow>
          </GanttBody>
        </div>
      </GanttChart>
    </div>
  ),
};
