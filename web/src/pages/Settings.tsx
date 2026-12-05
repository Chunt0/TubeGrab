import { useEffect, useRef, useState } from "react";
import { FileUp, Loader2, Trash2 } from "lucide-react";
import { api, type CookieStatus } from "../api";
import { useStore } from "../store";
import { Button, Confirm, Menu, MenuItem } from "../components/ui";

function CookieCount({ c }: { c: CookieStatus | null }) {
  if (!c) return null;
  if (!c.set) return <span className="font-mono text-[11px] text-faint">none</span>;
  return (
    <span className="font-mono text-[11px] text-muted tabular">
      {c.youtube} YouTube{c.count > c.youtube ? ` · ${c.count} in all` : ""}
      {c.expired > 0 && <span className="text-bad"> · {c.expired} expired</span>}
    </span>
  );
}

export function Settings() {
  const { toast } = useStore();
  const [cookies, setCookies] = useState<CookieStatus | null>(null);
  const [text, setText] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const file = useRef<HTMLInputElement>(null);

  useEffect(() => {
    api.settings().then((s) => setCookies(s.cookies)).catch((e) => toast({ kind: "bad", title: "Couldn't load settings", body: e.message }));
  }, [toast]);

  const save = async (value: string) => {
    setBusy(true);
    try {
      setCookies(await api.saveCookies(value));
      setText("");
      toast({ kind: "ok", title: "Cookies saved" });
    } catch (e) {
      toast({ kind: "bad", title: "Cookies not saved", body: (e as Error).message });
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    try {
      setCookies(await api.removeCookies());
      toast({ kind: "ok", title: "Cookies removed" });
    } catch (e) {
      toast({ kind: "bad", title: "Couldn't remove the cookies", body: (e as Error).message });
    }
  };

  return (
    <div className="mx-auto max-w-2xl pt-10">
      <h1 className="text-[15px] font-medium">Settings</h1>

      <section className="mt-10">
        <h2 className="flex items-center gap-2 border-b border-line pb-2 text-[13px] font-medium">
          YouTube cookies
          <CookieCount c={cookies} />
          <span className="flex-1" />
          {cookies?.set && (
            <Menu className="-my-1.5">
              {(close) => <MenuItem icon={Trash2} danger onClick={() => { close(); setConfirm(true); }}>Remove</MenuItem>}
            </Menu>
          )}
        </h2>
        <textarea
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder="cookies.txt"
          aria-label="YouTube cookies"
          spellCheck={false}
          autoComplete="off"
          rows={7}
          className="mt-4 block w-full resize-y rounded-sm border border-line-strong bg-transparent p-3 font-mono text-[11.5px] leading-relaxed text-fg/90 outline-none placeholder:text-faint focus:border-fg/40"
        />
        <div className="mt-3 flex items-center gap-2">
          <input ref={file} type="file" accept=".txt,.json,text/plain,application/json" className="hidden"
            onChange={async (e) => {
              const f = e.target.files?.[0];
              e.target.value = "";
              if (f) await save(await f.text());
            }} />
          <Button variant="ghost" onClick={() => file.current?.click()} disabled={busy}>
            <FileUp className="size-3.5" />File
          </Button>
          <span className="flex-1" />
          <Button variant="primary" onClick={() => save(text)} disabled={busy || !text.trim()} className="w-20">
            {busy ? <Loader2 className="size-4 animate-spin" /> : "Save"}
          </Button>
        </div>
      </section>

      <Confirm open={confirm} title="Remove the YouTube cookies?" confirmLabel="Remove"
        onConfirm={() => { setConfirm(false); void remove(); }} onClose={() => setConfirm(false)} />
    </div>
  );
}
