// textarea の中の caret の位置(textarea の左上からの px)。候補を caret の下に出すために使う。
// 同じ文字組みの見えない div に caret までの文字を流し込み、その後ろに置いた span の位置を測る

const copied = [
  "box-sizing",
  "width",
  "border-top-width",
  "border-right-width",
  "border-bottom-width",
  "border-left-width",
  "padding-top",
  "padding-right",
  "padding-bottom",
  "padding-left",
  "font-family",
  "font-size",
  "font-style",
  "font-weight",
  "line-height",
  "letter-spacing",
  "word-spacing",
  "tab-size",
  "text-indent",
  "text-transform",
];

export type CaretPosition = { top: number; left: number; height: number };

export function caretPosition(el: HTMLTextAreaElement, index: number): CaretPosition {
  const style = getComputedStyle(el);
  const mirror = document.createElement("div");
  for (const name of copied) mirror.style.setProperty(name, style.getPropertyValue(name));
  mirror.style.position = "absolute";
  mirror.style.visibility = "hidden";
  mirror.style.whiteSpace = "pre-wrap";
  mirror.style.overflowWrap = "break-word";
  mirror.textContent = el.value.slice(0, index);
  const marker = document.createElement("span");
  marker.textContent = "\u200b";
  mirror.appendChild(marker);
  document.body.appendChild(mirror);
  const lineHeight = parseFloat(style.lineHeight);
  const position = {
    top: marker.offsetTop - el.scrollTop,
    left: marker.offsetLeft - el.scrollLeft,
    height: Number.isNaN(lineHeight) ? parseFloat(style.fontSize) * 1.5 || 0 : lineHeight,
  };
  mirror.remove();
  return position;
}
