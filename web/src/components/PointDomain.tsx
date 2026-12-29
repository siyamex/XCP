import { useQuery } from "@tanstack/react-query";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { Alert } from "./ui";

export type Pointing = { nameservers: string[]; ipv4?: string; ipv6?: string };

/** What to set at the company where the domain was registered: these name servers, or else an A (and AAAA) record to this address. */
export function PointingText({ nameservers, ipv4, ipv6 }: Pointing) {
  const { t } = useTranslation();
  if (!nameservers.length && !ipv4 && !ipv6) return null;
  const addr = [ipv4, ipv6].filter(Boolean).join(" · ");
  return (
    <div className="space-y-1 text-sm">
      {nameservers.length > 0 && <p>{t("pointing.nameservers")} <span className="font-mono">{nameservers.join(", ")}</span></p>}
      {addr && <p className={nameservers.length ? "text-slate-500" : ""}>{t(nameservers.length ? "pointing.orAddress" : "pointing.address")} <span className="font-mono">{addr}</span></p>}
    </div>
  );
}

/** Whether the domain's DNS leads here now (ADR-0245); undefined while loading or when it cannot be asked. */
export function useDomainPointing(domainId?: string) {
  return useQuery({
    queryKey: ["domain-pointing", domainId], enabled: !!domainId, retry: false,
    queryFn: () => unwrap(api.GET("/domains/{id}/pointing", { params: { path: { id: domainId! } } })),
  });
}

/** Warns that a site on this domain cannot be opened yet, with the reason. Nothing when it points here. */
export function NotPointingAlert({ domainId }: { domainId?: string }) {
  const { t } = useTranslation();
  const p = useDomainPointing(domainId);
  if (!p.data || p.data.here) return null;
  return (
    <Alert>
      <p className="font-medium">{t("pointing.notHere", { domain: p.data.name })}</p>
      <p>{p.data.detail}</p>
      <button type="button" className="mt-1 underline" disabled={p.isFetching} onClick={() => void p.refetch()}>{t("pointing.checkAgain")}</button>
    </Alert>
  );
}

/** Where the account's primary domain should point: its zone's name servers and the address of its @ records. Undefined while
 * loading or when the account has no zone for it here (no DNS feature, or DNS kept elsewhere). */
// shortcut: only the primary domain's zone is read; other zones have the same name servers unless the server names none (then ns1/ns2 of each zone).
export function useAccountPointing(accountId?: string, domain?: string): Pointing | undefined {
  const zones = useQuery({
    queryKey: ["pointing-zones", accountId], enabled: !!accountId, retry: false,
    queryFn: () => unwrap(api.GET("/dns/zones", { params: { query: { account_id: accountId } } })),
  });
  const zoneId = zones.data?.items.find((z) => z.name === domain)?.id;
  const zone = useQuery({
    queryKey: ["zone", zoneId], enabled: !!zoneId, retry: false,
    queryFn: () => unwrap(api.GET("/dns/zones/{id}", { params: { path: { id: zoneId! } } })),
  });
  if (!zone.data) return undefined;
  const at = (type: string) => zone.data.records?.find((r) => r.name === "@" && r.type === type)?.content;
  return { nameservers: zone.data.nameservers ?? [], ipv4: at("A"), ipv6: at("AAAA") };
}
