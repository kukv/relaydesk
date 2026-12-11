import { Toast } from "../ui/Toast";
import { clearNotice, useNotice } from "./notice";

export function NoticeHost() {
  const notice = useNotice();
  return (
    <Toast
      key={notice?.id}
      message={notice?.message ?? null}
      action={notice?.action}
      onClose={clearNotice}
    />
  );
}
