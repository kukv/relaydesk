import type { Meta, StoryObj } from "@storybook/react-vite";
import { useState } from "react";
import { Button } from "./Button";
import { Toast } from "./Toast";

const meta: Meta<typeof Toast> = { title: "ui/Toast", component: Toast };
export default meta;

function Demo({ withAction }: { withAction: boolean }) {
  const [message, setMessage] = useState<string | null>("TM-42 を「完了」にしました");
  return (
    <div className="h-64 p-6">
      <Button variant="secondary" onClick={() => setMessage("TM-42 を「完了」にしました")}>
        通知を出す
      </Button>
      <Toast
        message={message}
        action={withAction ? { label: "元に戻す", onAction: () => {} } : undefined}
        onClose={() => setMessage(null)}
      />
    </div>
  );
}

export const 元に戻す付き: StoryObj<typeof Toast> = { render: () => <Demo withAction /> };
export const 文言だけ: StoryObj<typeof Toast> = { render: () => <Demo withAction={false} /> };
