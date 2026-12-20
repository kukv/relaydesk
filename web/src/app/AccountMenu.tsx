import { useState, type ReactNode } from "react";
import { useMyInvitations } from "../features/session/useMyInvitations";
import { useSession } from "../features/session/useSession";
import { activateTheme, getThemePref, setThemePref, type ThemePref } from "../theme/theme";
import { Avatar } from "../ui/Avatar";
import { cx } from "../ui/cx";
import { IconButton } from "../ui/IconButton";
import { Menu, type MenuItem } from "../ui/Menu";
import { useApp } from "./AppProviders";

const themes: { value: ThemePref; label: string }[] = [
  { value: "light", label: "ライト" },
  { value: "dark", label: "ダーク" },
  { value: "system", label: "OS に従う" },
];

/**
 * アカウントのメニュー: テーマ / 招待(届いていれば件数)/ 接続中のアプリ(MCP が有効なときだけ)/
 * システム管理(システム管理者だけ)/ サインアウト。
 * 広い画面はサイドメニューの下、スマホは上部の帯に置く(ボタンの中身と大きさは置き場所が icon・className で渡す)。
 * 未応答の招待があればボタンの名前で件数を伝える(印は置き場所が AccountAvatar で自分のアバターに付ける)。
 */
export function AccountMenu({
  icon,
  className,
  onNavigate,
  onSignOut,
}: {
  icon: ReactNode;
  className?: string;
  onNavigate: (href: string) => void;
  onSignOut: () => void;
}) {
  const me = useSession().data;
  const { mcpUrl } = useApp();
  const [theme, setTheme] = useState(getThemePref);
  // 所属があると / から招待の画面へは移らないので、ここを招待の入口にする
  const invitationCount = useMyInvitations().data?.length ?? 0;

  const chooseTheme = (p: ThemePref) => {
    setThemePref(p);
    activateTheme(p);
    setTheme(p);
  };
  const items: MenuItem[] = [
    ...themes.map((t) => ({ label: t.label, checked: theme === t.value, onSelect: () => chooseTheme(t.value) })),
    "separator",
    {
      label: invitationCount > 0 ? `招待(${invitationCount} 件)` : "招待",
      onSelect: () => onNavigate("/invitations"),
    },
    ...(mcpUrl !== undefined ? [{ label: "接続中のアプリ", onSelect: () => onNavigate("/connections") }] : []),
    ...(me?.systemAdmin ? [{ label: "システム管理", onSelect: () => onNavigate("/admin") }] : []),
    { label: "サインアウト", onSelect: onSignOut },
  ];
  const trigger = (
    <IconButton
      size="sm"
      label={invitationCount > 0 ? `アカウントのメニュー(未応答の招待 ${invitationCount} 件)` : "アカウントのメニュー"}
      className={className}
      icon={icon}
    />
  );
  return <Menu trigger={trigger} items={items} />;
}

/**
 * 自分のアバター。未応答の招待があれば右上に印を付ける(所属があると招待に気づく場所がアカウントのメニューしか無いため)。
 * ringClassName は印の縁取りで、置き場所の背景の色に合わせる。
 */
export function AccountAvatar({
  name,
  size,
  ringClassName,
}: {
  name: string;
  size?: "sm" | "md" | "lg";
  ringClassName: string;
}) {
  const pending = (useMyInvitations().data?.length ?? 0) > 0;
  return (
    <span className="relative inline-flex shrink-0">
      <Avatar kind="user" name={name} size={size} />
      {pending && (
        <span
          data-invitation-dot
          aria-hidden="true"
          className={cx("absolute -top-0.5 -right-0.5 size-2.5 rounded-full bg-accent ring-2", ringClassName)}
        />
      )}
    </span>
  );
}
