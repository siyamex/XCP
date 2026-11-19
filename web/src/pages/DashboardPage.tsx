import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { Alert, Card } from "../components/ui";
import { DashboardAnnouncements } from "./AnnouncementsCard";
import { ResellerDashboard } from "./ResellerPages";
import { ServerDashboard } from "./ServerPages";

export function DashboardPage() {
  const { t } = useTranslation();
  const { data: me } = useMe();
  if (!me) return null;
  return (
    <div className="space-y-6">
      <h1 className="text-2xl font-bold">{t("dashboard.welcome", { name: me.username })}</h1>
      {!me.totp_enabled && !me.passkeys && (
        <Alert kind="info">
          {t("dashboard.enable2fa")}{" "}
          <Link to="/account/security" className="font-medium underline">{t("dashboard.enable2faLink")}</Link>
        </Alert>
      )}
      {me.role === "admin" ? <OpenAlerts /> : <DashboardAnnouncements />}
      {me.role === "admin" ? <ServerDashboard /> : me.role === "reseller" ? <ResellerDashboard /> : (
        <Card>
          <p className="text-sm text-slate-600 dark:text-slate-400">{t("dashboard.intro")}</p>
        </Card>
      )}
    </div>
  );
}

/** A line about the open alerts (ADM-NOT-02), linking to them. */
function OpenAlerts() {
  const { t } = useTranslation();
  const q = useQuery({ queryKey: ["alerts"], queryFn: () => unwrap(api.GET("/server/alerts")), refetchInterval: 60_000, retry: false });
  const open = q.data?.open ?? [];
  if (open.length === 0) return null;
  const critical = open.some((a) => a.severity === "critical");
  return (
    <Alert kind={critical ? "error" : "info"}>
      {t("alerts.dashboard", { count: open.length })}{" "}
      <Link to="/alerts" className="font-medium underline">{t("alerts.dashboardLink")}</Link>
    </Alert>
  );
}
