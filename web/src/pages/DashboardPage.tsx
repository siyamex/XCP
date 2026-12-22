import { useQuery } from "@tanstack/react-query";
import { Link } from "@tanstack/react-router";
import { useTranslation } from "react-i18next";
import { api, unwrap } from "../api/client";
import { useMe } from "../auth";
import { Alert, Card } from "../components/ui";
import { DashboardAnnouncements } from "./AnnouncementsCard";
import { ResellerDashboard } from "./ResellerPages";
import { ServerDashboard } from "./ServerPages";
import { SecureNotice, ToolsHome } from "./ToolsHome";

/** Home: the tools of the role in sections, and the overview (server or account figures). */
export function DashboardPage() {
  const { t } = useTranslation();
  const { data: me } = useMe();
  if (!me) return null;
  const overview = me.role === "admin" ? <ServerDashboard /> : me.role === "reseller" ? <ResellerDashboard /> : (
    <Card>
      <p className="text-sm text-slate-600 dark:text-slate-400">{t("dashboard.intro")}</p>
    </Card>
  );
  const notices = (
    <>
      <SecureNotice />
      {me.role === "admin" ? <OpenAlerts /> : <DashboardAnnouncements />}
    </>
  );
  return <ToolsHome overview={overview} notices={notices} />;
}

/** A line about the open alerts (ADM-NOT-02), linking to them. */
function OpenAlerts() {
  const { t } = useTranslation();
  const areas = useMe().data?.staff_areas; // a staff login sees alerts only with the monitoring area
  const q = useQuery({ queryKey: ["alerts"], queryFn: () => unwrap(api.GET("/server/alerts")), refetchInterval: 60_000, retry: false, enabled: !areas || areas.includes("monitoring") });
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
