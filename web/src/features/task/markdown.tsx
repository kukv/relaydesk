import type { Nodes, Parent, PhrasingContent, Root } from "mdast";
import { FileText, Image } from "lucide-react";
import { createContext, useContext, type ComponentType, type ReactNode } from "react";
import ReactMarkdown, { defaultUrlTransform, type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import { MentionChip } from "../../ui/Chip";
import { Prose } from "../../ui/Prose";
import { useTeams } from "../tasks/useTasks";
import { useMembers } from "../workspace/useMembers";

// タスクの本文・コメントの Markdown(GFM)。生の HTML は描かない(rehype-raw を入れない)。
// メンションのトークン <@user|team|agent:UUID> は名前のチップに、attachment:<ID> のリンクと画像は差し込んだ部品に渡す

export type AttachmentLinkProps = { workspaceId: string; attachmentId: string; children: ReactNode };
export type AttachmentImageProps = { workspaceId: string; attachmentId: string; alt: string };

type Props = {
  source: string;
  workspaceId: string;
  // 添付の描き方(download-url を取って開く・描くのは Task 13 の AttachmentLink / AttachmentImage)。
  // 省くとファイル名だけを出す
  attachmentLink?: ComponentType<AttachmentLinkProps>;
  attachmentImage?: ComponentType<AttachmentImageProps>;
};

const attachmentPrefix = "attachment:";

// リンク(添付のボタンを含む)の中かどうか。リンクの中の画像をリンクにすると、リンクの中にリンクができてしまう
const InLink = createContext(false);

// 添付でない画像。読み込まない。外の URL を <img> にすると、開いた人のブラウザが URL に入れた中身(エージェントが
// 読んだコードなど)をクリックなしで外へ送ってしまうため。開くかは人が決められるようリンクにする(リンクの中なら文字だけ)
function ExternalImage({ src, alt }: { src?: string; alt?: string }) {
  const inLink = useContext(InLink);
  const label = alt || src || "";
  if (!src || inLink) {
    return <span>{label}</span>;
  }
  return (
    <a href={src} target="_blank" rel="noopener noreferrer">
      {label}
    </a>
  );
}
const mentionPattern =
  /<@(user|team|agent):([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})>/g;

// 文字の節の中のトークンだけを置き換える(コード・リンクの URL の中は文字の節でないので触らない)
function splitMentions(value: string): PhrasingContent[] {
  const out: PhrasingContent[] = [];
  let last = 0;
  for (const m of value.matchAll(mentionPattern)) {
    if (m.index > last) out.push({ type: "text", value: value.slice(last, m.index) });
    out.push({
      type: "text",
      value: m[0],
      data: { hName: "span", hProperties: { dataMentionKind: m[1], dataMentionId: m[2] } },
    });
    last = m.index + m[0].length;
  }
  if (last < value.length) out.push({ type: "text", value: value.slice(last) });
  return out;
}

function replaceMentions(node: Nodes): void {
  if (!("children" in node)) return;
  const parent = node as Parent;
  parent.children = parent.children.flatMap((child) => {
    if (child.type === "text" && child.data?.hName === undefined) {
      return splitMentions(child.value);
    }
    replaceMentions(child);
    return [child];
  }) as Parent["children"];
}

function remarkMentions() {
  return (tree: Root) => replaceMentions(tree);
}

// attachment: は react-markdown の既定では消されるので通す。他は既定の扱い(危ない URL を消す)
function urlTransform(url: string): string {
  return url.startsWith(attachmentPrefix) ? url : defaultUrlTransform(url);
}

// react-markdown が部品に渡す node(構文木)を DOM の属性にしない
function withoutNode<T extends { node?: unknown }>(props: T): Omit<T, "node"> {
  const rest = { ...props };
  delete rest.node;
  return rest;
}

function DefaultAttachmentLink({ children }: AttachmentLinkProps) {
  return (
    <span className="inline-flex items-center gap-1">
      <FileText aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={1.8} />
      {children}
    </span>
  );
}

function DefaultAttachmentImage({ alt }: AttachmentImageProps) {
  return (
    <span className="inline-flex items-center gap-1">
      <Image aria-hidden="true" className="size-3.5 text-ink-sub" strokeWidth={1.8} />
      {alt}
    </span>
  );
}

export function Markdown({
  source,
  workspaceId,
  attachmentLink: AttachmentLink = DefaultAttachmentLink,
  attachmentImage: AttachmentImage = DefaultAttachmentImage,
}: Props) {
  const members = useMembers(workspaceId).data ?? [];
  const teams = useTeams(workspaceId).data ?? [];

  const mentionName = (kind: string, id: string): string => {
    const name =
      kind === "team"
        ? teams.find((t) => t.id === id)?.name
        : members.find((m) => m.principal.kind === kind && m.principal.id === id)?.displayName;
    return name ?? "不明な相手";
  };

  const components: Components = {
    span: (props) => {
      const kind = (props as Record<string, unknown>)["data-mention-kind"];
      const id = (props as Record<string, unknown>)["data-mention-id"];
      if (typeof kind === "string" && typeof id === "string") {
        return <MentionChip name={mentionName(kind, id)} />;
      }
      return <span {...withoutNode(props)} />;
    },
    a: ({ href, children, ...props }) => {
      if (href?.startsWith(attachmentPrefix)) {
        return (
          <InLink.Provider value={true}>
            <AttachmentLink workspaceId={workspaceId} attachmentId={href.slice(attachmentPrefix.length)}>
              {children}
            </AttachmentLink>
          </InLink.Provider>
        );
      }
      return (
        <InLink.Provider value={true}>
          <a {...withoutNode(props)} href={href} target="_blank" rel="noopener noreferrer">
            {children}
          </a>
        </InLink.Provider>
      );
    },
    img: ({ src, alt }) => {
      if (typeof src === "string" && src.startsWith(attachmentPrefix)) {
        return (
          <AttachmentImage workspaceId={workspaceId} attachmentId={src.slice(attachmentPrefix.length)} alt={alt ?? ""} />
        );
      }
      return <ExternalImage src={typeof src === "string" ? src : undefined} alt={alt} />;
    },
    // チェックリストの印は読み取りだけ。名前が無いと読み上げで何の印か分からないので付ける
    input: ({ checked, ...props }) => (
      <input {...withoutNode(props)} checked={checked} disabled aria-label={checked ? "済み" : "未完了"} />
    ),
  };

  return (
    <Prose>
      <ReactMarkdown remarkPlugins={[remarkGfm, remarkMentions]} urlTransform={urlTransform} components={components}>
        {source}
      </ReactMarkdown>
    </Prose>
  );
}
