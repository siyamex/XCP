import { useQuery } from "@tanstack/react-query";
import { useEffect } from "react";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "./api/client";
import type { components } from "./api/schema";
import { useMe } from "./auth";

export type BrandingView = components["schemas"]["BrandingView"];

/** The branding of the current pages (ADM-UI-01): the login page's when signed out. */
export function useBranding() {
  const me = useMe();
  const authed = !!me.data;
  return useQuery({
    queryKey: ["branding", authed ? me.data!.id : "public"],
    queryFn: () => (authed ? unwrap(api.GET("/me/branding")) : unwrap(api.GET("/branding"))),
    enabled: !me.isPending,
    staleTime: 5 * 60_000,
    retry: false,
  });
}

/** The product name: the branding's, else XCP's. */
export function useProductName() {
  const { t } = useTranslation();
  return useBranding().data?.product_name || t("app.name");
}

function setLink(id: string, rel: string, href: string | undefined) {
  let el = document.getElementById(id) as HTMLLinkElement | null;
  if (!href) {
    el?.remove();
    return;
  }
  if (!el) {
    el = document.createElement("link");
    el.id = id;
    el.rel = rel;
    document.head.appendChild(el);
  }
  if (el.getAttribute("href") !== href) el.href = href;
}

/** Applies the branding to the document: title, favicon and stylesheets. */
export function BrandingEffects() {
  const b = useBranding().data;
  const name = useProductName();
  useEffect(() => { document.title = name; }, [name]);
  useEffect(() => {
    setLink("xcp-favicon", "icon", b?.favicon_url || undefined);
    const urls = b?.css_urls ?? [];
    for (let i = 0; i < 2; i++) setLink(`xcp-brand-css-${i}`, "stylesheet", urls[i]);
  }, [b]);
  return null;
}

/** The logo, or the product name when there is none. */
export function BrandMark({ className }: { className?: string }) {
  const b = useBranding().data;
  const name = useProductName();
  if (b?.logo_url) return <img src={b.logo_url} alt={name} className={className ?? "h-8 max-w-[11rem] object-contain"} />;
  return <span className="text-lg font-bold text-brand">{name}</span>;
}

/** The footer text, if any. */
export function BrandFooter() {
  const b = useBranding().data;
  if (!b?.footer) return null;
  return <footer className="px-4 py-3 text-center text-xs text-slate-500">{b.footer}</footer>;
}
