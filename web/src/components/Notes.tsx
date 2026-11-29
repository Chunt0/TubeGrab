import { Fragment, type ReactNode } from "react";
import { cx } from "../lib/format";

/** **bold** inside a line */
function inline(text: string): ReactNode[] {
  return text.split(/(\*\*[^*]+\*\*)/g).map((part, i) =>
    part.startsWith("**") && part.endsWith("**") && part.length > 4
      ? <strong key={i} className="font-medium text-fg">{part.slice(2, -2)}</strong>
      : <Fragment key={i}>{part}</Fragment>);
}

/** Notes a person or an agent wrote: paragraphs, "## " headings, "- " lists, **bold**. */
export function Notes({ text, className }: { text: string; className?: string }) {
  const blocks = text.trim().split(/\n\s*\n/);
  return (
    <div className={cx("space-y-3 text-[13.5px] leading-relaxed text-fg/80", className)}>
      {blocks.map((b, i) => {
        const lines = b.split("\n").map((l) => l.trimEnd()).filter(Boolean);
        const out: ReactNode[] = [];
        let list: string[] = [];
        const flush = () => {
          if (list.length) out.push(
            <ul key={`l${out.length}`} className="list-disc space-y-1 pl-4 marker:text-faint">
              {list.map((l, j) => <li key={j}>{inline(l)}</li>)}
            </ul>);
          list = [];
        };
        let para: string[] = [];
        const flushPara = () => {
          if (para.length) out.push(<p key={`p${out.length}`} className="whitespace-pre-line break-words">{inline(para.join("\n"))}</p>);
          para = [];
        };
        for (const l of lines) {
          if (/^\s*[-•*] /.test(l)) { flushPara(); list.push(l.replace(/^\s*[-•*] /, "")); }
          else if (l.startsWith("#")) {
            flushPara(); flush();
            out.push(<h3 key={`h${out.length}`} className="pt-1 text-[12px] font-medium uppercase tracking-wide text-muted">{l.replace(/^#+\s*/, "")}</h3>);
          } else { flush(); para.push(l); }
        }
        flushPara(); flush();
        return <div key={i} className="space-y-2">{out}</div>;
      })}
    </div>
  );
}
