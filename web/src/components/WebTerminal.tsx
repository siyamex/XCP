import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { useEffect, useRef } from "react";

// xterm.js adds <style> elements for its colours and sizes; the panel's CSP
// lets a <style> element in only with the page's nonce (set by the server in
// <meta name="csp-nonce">), so new <style> elements get it.
const nonce = document.querySelector<HTMLMetaElement>('meta[name="csp-nonce"]')?.content ?? "";
let patched = false;
function nonceStyles() {
  if (patched || !nonce) return;
  patched = true;
  const create = document.createElement.bind(document);
  document.createElement = ((tag: string, options?: ElementCreationOptions) => {
    const el = create(tag, options);
    if (tag.toLowerCase() === "style") el.setAttribute("nonce", nonce);
    return el;
  }) as typeof document.createElement;
}

/** Why a terminal ended, from the WebSocket's close code (ADR-0042). */
export type TerminalEnd = "exited" | "idle" | "signedOut" | "failed" | "refused";

function endOf(code: number): TerminalEnd {
  switch (code) {
    case 1000: return "exited";
    case 4000: return "idle";
    case 4001: return "signedOut";
    case 4002: return "failed";
  }
  return "refused";
}

/** A web terminal: the account's login shell over a WebSocket (USR-ADV-03). Loaded only when opened. */
export default function WebTerminal({ accountId, url, onEnd }: { accountId?: string; url?: string; onEnd: (why: TerminalEnd) => void }) {
  const box = useRef<HTMLDivElement>(null);
  const ended = useRef(onEnd);
  ended.current = onEnd;
  useEffect(() => {
    const el = box.current;
    if (!el) return;
    nonceStyles();
    const term = new Terminal({ cursorBlink: true, fontSize: 14, fontFamily: "ui-monospace, SFMono-Regular, Menlo, Consolas, monospace", theme: { background: "#0f172a" } });
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    fit.fit();
    const scheme = location.protocol === "https:" ? "wss:" : "ws:";
    const path = url ?? `/api/v1/accounts/${encodeURIComponent(accountId ?? "")}/terminal`;
    const ws = new WebSocket(`${scheme}//${location.host}${path}?cols=${term.cols}&rows=${term.rows}`);
    ws.binaryType = "arraybuffer";
    let closedHere = false;
    const enc = new TextEncoder();
    const send = (b: Uint8Array | string) => { if (ws.readyState === WebSocket.OPEN) ws.send(b); };
    ws.onopen = () => term.focus();
    ws.onmessage = (e) => { if (typeof e.data !== "string") term.write(new Uint8Array(e.data as ArrayBuffer)); };
    ws.onclose = (e) => { if (!closedHere) ended.current(endOf(e.code)); };
    const subs = [
      term.onData((d) => send(enc.encode(d))),
      term.onBinary((d) => send(Uint8Array.from(d, (c) => c.charCodeAt(0) & 0xff))),
      term.onResize(({ cols, rows }) => send(JSON.stringify({ type: "resize", cols, rows }))),
    ];
    const ro = new ResizeObserver(() => { try { fit.fit(); } catch { /* not laid out */ } });
    ro.observe(el);
    return () => {
      closedHere = true;
      ro.disconnect();
      subs.forEach((s) => s.dispose());
      ws.close();
      term.dispose();
    };
  }, [accountId, url]);
  return <div ref={box} className="h-[60vh] w-full overflow-hidden rounded bg-slate-900 p-2" />;
}
