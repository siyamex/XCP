import { useQuery } from "@tanstack/react-query";
import { useNavigate, useParams } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { ErrorAlert } from "../components/ErrorAlert";
import { Alert, Spinner } from "../components/ui";

/** A page of a plugin, in a frame that has no origin: no cookies, no access to the panel's pages or API (ADR-0115). */
export function PluginFramePage() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const { pluginId, index } = useParams({ strict: false }) as { pluginId: string; index: string };
  const frame = useRef<HTMLIFrameElement>(null);
  const [toast, setToast] = useState("");
  const me = useQuery({ queryKey: ["me"], queryFn: () => unwrap(api.GET("/me")), staleTime: 60_000 });
  const q = useQuery({
    queryKey: ["plugin-open", pluginId, index],
    queryFn: () => unwrap(api.POST("/me/plugins/{id}/open", { params: { path: { id: pluginId } }, body: { index: Number(index) } })),
    retry: false,
    staleTime: 30 * 60_000,
  });
  useEffect(() => {
    const onMessage = (e: MessageEvent) => {
      if (e.source !== frame.current?.contentWindow || !e.data) return;
      if (e.data.type === "xcp:hello") {
        frame.current?.contentWindow?.postMessage({ type: "xcp:init", theme: document.documentElement.classList.contains("dark") ? "dark" : "light", role: me.data?.role ?? "", locale: i18n.language }, "*");
      } else if (e.data.type === "xcp:toast" && typeof e.data.text === "string") {
        setToast(e.data.text.slice(0, 200));
        window.setTimeout(() => setToast(""), 4000);
      }
    };
    window.addEventListener("message", onMessage);
    return () => window.removeEventListener("message", onMessage);
  }, [me.data?.role, i18n.language]);
  if (q.isPending) return <Spinner />;
  if (!q.data) {
    return (
      <div className="space-y-3">
        <ErrorAlert error={q.error} />
        <button type="button" className="text-sm underline" onClick={() => void navigate({ to: "/" })}>{t("common.back")}</button>
      </div>
    );
  }
  return (
    <div className="space-y-2">
      {toast && <Alert kind="info">{toast}</Alert>}
      <iframe ref={frame} title={t("plugins.frame")} src={q.data.url} sandbox="allow-scripts allow-forms" referrerPolicy="no-referrer"
        className="h-[calc(100vh-9rem)] w-full rounded-lg border border-slate-200 bg-white dark:border-slate-700" />
    </div>
  );
}
