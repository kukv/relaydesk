import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "./Button";
import { Dialog } from "./Dialog";
import { Kbd } from "./Kbd";
import { TextField } from "./TextField";

const meta: Meta<typeof Dialog> = { title: "ui/Dialog", component: Dialog };
export default meta;

function Demo() {
  const [open, setOpen] = useState(true);
  return (
    <div className="p-6">
      <Button variant="secondary" onClick={() => setOpen(true)}>
        開く
      </Button>
      <Dialog
        open={open}
        onOpenChange={setOpen}
        title="新規タスク"
        footer={
          <>
            <Button variant="secondary" onClick={() => setOpen(false)}>
              キャンセル
            </Button>
            <Button variant="primary" onClick={() => setOpen(false)}>
              作成<Kbd>⌘↵</Kbd>
            </Button>
          </>
        }
      >
        <TextField label="タイトル" value="添付ファイルのプレビュー" onChange={() => {}} />
      </Dialog>
    </div>
  );
}

export const 作成: StoryObj<typeof Dialog> = { render: () => <Demo /> };
