import { createRootRoute, createRoute, createRouter, Outlet } from "@tanstack/react-router";
import { AppLayout } from "./components/AppLayout";
import { AccountCreatePage, AccountDetailPage, AccountsPage } from "./pages/AccountsPage";
import { DashboardPage } from "./pages/DashboardPage";
import { DnsSettingsPage, ZonePage, ZonesPage } from "./pages/DnsPage";
import { MyDomainsPage } from "./pages/DomainsPage";
import { FeatureListsPage } from "./pages/FeatureListsPage";
import { LoginPage } from "./pages/LoginPage";
import { PackageEditPage, PackagesPage } from "./pages/PackagesPage";
import { SecurityPage } from "./pages/SecurityPage";
import { SslPage } from "./pages/SslPage";
import { DatabasesPage } from "./pages/DatabasesPage";
import { EmailPage } from "./pages/EmailPage";
import { FilesPage } from "./pages/FilesPage";
import { CronPage } from "./pages/CronPage";
import { SshPage } from "./pages/SshPage";
import { BackupsPage } from "./pages/BackupsPage";
import { FtpPage } from "./pages/FtpPage";
import { FirewallPage } from "./pages/FirewallPage";
import { IpsPage } from "./pages/IpsPage";
import { AlertsPage } from "./pages/AlertsPage";
import { BrandingPage } from "./pages/BrandingPage";
import { AuditPage } from "./pages/AuditPage";
import { UsagePage } from "./pages/UsagePage";
import { ApiExplorerPage } from "./pages/ApiExplorerPage";
import { BrandingEffects } from "./branding";
import { ResellersPage } from "./pages/ResellerPages";
import { MessagesPage } from "./pages/MessagesPage";
import { SettingsPage } from "./pages/SettingsPage";
import { DevToolsPage } from "./pages/DevToolsPage";
import { GitPage } from "./pages/GitPage";
import { AppsPage } from "./pages/AppsPage";
import { InstallerPage } from "./pages/InstallerPage";
import { WordPressPage } from "./pages/WordPressPage";
import { ImportPage } from "./pages/ImportPage";
import { TransferPage } from "./pages/TransferPage";
import { WAFPage } from "./pages/WAFPage";
import { RedisPage } from "./pages/RedisPage";
import { MalwarePage } from "./pages/MalwarePage";
import { AdvisorPage } from "./pages/AdvisorPage";
import { TicketsPage } from "./pages/TicketsPage";
import { WebhooksPage } from "./pages/WebhooksPage";
import { MofhPage } from "./pages/MofhPage";
import { BillingPage } from "./pages/BillingPage";
import { MyPlanPage } from "./pages/MyPlanPage";
import { SitePage } from "./pages/SitePage";
import { StorePage } from "./pages/StorePage";
import { PublicArchivePage } from "./pages/PublicArchivePage";
import { DnsClusterPage } from "./pages/DnsClusterPage";
import { DnsProvidersPage } from "./pages/DnsProvidersPage";
import { DbServersPage } from "./pages/DbServersPage";
import { NodesPage } from "./pages/NodesPage";
import { PluginFramePage } from "./pages/PluginFramePage";
import { MarketplacePage } from "./pages/PluginsPage";
import { SsoPage } from "./pages/SsoPage";
import { StaffPage } from "./pages/StaffPage";
import { SupportRedeemPage } from "./pages/SupportRedeemPage";
import { ResellerDnsTemplatePage } from "./pages/ResellerDnsTemplatePage";
import { ResourcesPage } from "./pages/ResourcesPage";
import { TeamPage } from "./pages/TeamPage";
import { DdnsPage } from "./pages/DdnsPage";
import { RootTerminalPage } from "./pages/RootTerminalPage";
import { JobsPage, ServicesPage, SessionsPage } from "./pages/ServerPages";
import { StatsPage } from "./pages/StatsPage";
import { ResetPasswordPage } from "./pages/ResetPasswordPage";
import { VerifyEmailPage } from "./pages/VerifyEmailPage";

const rootRoute = createRootRoute({ component: () => <><BrandingEffects /><Outlet /></> });

const loginRoute = createRoute({ getParentRoute: () => rootRoute, path: "/login", component: LoginPage });
const resetRoute = createRoute({ getParentRoute: () => rootRoute, path: "/reset-password", component: ResetPasswordPage });
const verifyEmailRoute = createRoute({ getParentRoute: () => rootRoute, path: "/verify-email", component: VerifyEmailPage });
const supportRoute = createRoute({ getParentRoute: () => rootRoute, path: "/support/$token", component: SupportRedeemPage });
const storeRoute = createRoute({ getParentRoute: () => rootRoute, path: "/store", component: StorePage });
const archiveRoute = createRoute({ getParentRoute: () => rootRoute, path: "/archives/$address", component: PublicArchivePage });

// Pathless layout: every child needs a logged-in user (AppLayout redirects otherwise).
const appRoute = createRoute({ getParentRoute: () => rootRoute, id: "app", component: AppLayout });
const dashboardRoute = createRoute({ getParentRoute: () => appRoute, path: "/", component: DashboardPage });
const securityRoute = createRoute({ getParentRoute: () => appRoute, path: "/account/security", component: SecurityPage });

const packagesRoute = createRoute({ getParentRoute: () => appRoute, path: "/packages", component: PackagesPage });
const packageEditRoute = createRoute({ getParentRoute: () => appRoute, path: "/packages/$packageId", component: PackageEditPage });
const accountsRoute = createRoute({ getParentRoute: () => appRoute, path: "/accounts", component: AccountsPage });
const accountNewRoute = createRoute({ getParentRoute: () => appRoute, path: "/accounts/new", component: AccountCreatePage });
const accountRoute = createRoute({ getParentRoute: () => appRoute, path: "/accounts/$accountId", component: AccountDetailPage });
const featureListsRoute = createRoute({ getParentRoute: () => appRoute, path: "/feature-lists", component: FeatureListsPage });
const domainsRoute = createRoute({ getParentRoute: () => appRoute, path: "/domains", component: MyDomainsPage });
const zonesRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns", component: ZonesPage });
const dnsClusterRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns/cluster", component: DnsClusterPage });
const dbServersRoute = createRoute({ getParentRoute: () => appRoute, path: "/db-servers", component: DbServersPage });
const nodesRoute = createRoute({ getParentRoute: () => appRoute, path: "/nodes", component: NodesPage });
const pluginsRoute = createRoute({ getParentRoute: () => appRoute, path: "/plugins", component: MarketplacePage });
const pluginFrameRoute = createRoute({ getParentRoute: () => appRoute, path: "/plugin/$pluginId/$index", component: PluginFramePage });
const dnsProvidersRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns/providers", component: DnsProvidersPage });
const dnsSettingsRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns/settings", component: DnsSettingsPage });
const zoneRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns/$zoneId", component: ZonePage });
const sslRoute = createRoute({ getParentRoute: () => appRoute, path: "/ssl", component: SslPage });
const databasesRoute = createRoute({ getParentRoute: () => appRoute, path: "/databases", component: DatabasesPage });
const emailRoute = createRoute({ getParentRoute: () => appRoute, path: "/email", component: EmailPage });
const filesRoute = createRoute({ getParentRoute: () => appRoute, path: "/files", component: FilesPage });
const ftpRoute = createRoute({ getParentRoute: () => appRoute, path: "/ftp", component: FtpPage });
const cronRoute = createRoute({ getParentRoute: () => appRoute, path: "/cron", component: CronPage });
const sshRoute = createRoute({ getParentRoute: () => appRoute, path: "/ssh", component: SshPage });
const devToolsRoute = createRoute({ getParentRoute: () => appRoute, path: "/devtools", component: DevToolsPage });
const gitRoute = createRoute({ getParentRoute: () => appRoute, path: "/git", component: GitPage });
const appsRoute = createRoute({ getParentRoute: () => appRoute, path: "/apps", component: AppsPage });
const installerRoute = createRoute({ getParentRoute: () => appRoute, path: "/installer", component: InstallerPage });
const wordpressRoute = createRoute({ getParentRoute: () => appRoute, path: "/wordpress", component: WordPressPage });
const importRoute = createRoute({ getParentRoute: () => appRoute, path: "/imports", component: ImportPage });
const transferRoute = createRoute({ getParentRoute: () => appRoute, path: "/transfers", component: TransferPage });
const wafRoute = createRoute({ getParentRoute: () => appRoute, path: "/waf", component: WAFPage });
const redisRoute = createRoute({ getParentRoute: () => appRoute, path: "/redis", component: RedisPage });
const malwareRoute = createRoute({ getParentRoute: () => appRoute, path: "/malware", component: MalwarePage });
const advisorRoute = createRoute({ getParentRoute: () => appRoute, path: "/advisor", component: AdvisorPage });
const resourcesRoute = createRoute({ getParentRoute: () => appRoute, path: "/resources", component: ResourcesPage });
const resellerDnsTemplateRoute = createRoute({ getParentRoute: () => appRoute, path: "/dns-template", component: ResellerDnsTemplatePage });
const mofhRoute = createRoute({ getParentRoute: () => appRoute, path: "/mofh", component: MofhPage });
const billingRoute = createRoute({ getParentRoute: () => appRoute, path: "/billing", component: BillingPage });
const myPlanRoute = createRoute({ getParentRoute: () => appRoute, path: "/my-plan", component: MyPlanPage });
const webhooksRoute = createRoute({ getParentRoute: () => appRoute, path: "/webhooks", component: WebhooksPage });
const ticketsRoute = createRoute({ getParentRoute: () => appRoute, path: "/tickets", component: TicketsPage });
const ssoRoute = createRoute({ getParentRoute: () => appRoute, path: "/sso", component: SsoPage });
const staffRoute = createRoute({ getParentRoute: () => appRoute, path: "/staff", component: StaffPage });
const teamRoute = createRoute({ getParentRoute: () => appRoute, path: "/team", component: TeamPage });
const ddnsRoute = createRoute({ getParentRoute: () => appRoute, path: "/ddns", component: DdnsPage });
const statsRoute = createRoute({ getParentRoute: () => appRoute, path: "/stats", component: StatsPage });
const backupsRoute = createRoute({ getParentRoute: () => appRoute, path: "/backups", component: BackupsPage });
const servicesRoute = createRoute({ getParentRoute: () => appRoute, path: "/services", component: ServicesPage });
const rootTerminalRoute = createRoute({ getParentRoute: () => appRoute, path: "/server/terminal", component: RootTerminalPage });
const jobsRoute = createRoute({ getParentRoute: () => appRoute, path: "/jobs", component: JobsPage });
const settingsRoute = createRoute({ getParentRoute: () => appRoute, path: "/settings", component: SettingsPage });
const firewallRoute = createRoute({ getParentRoute: () => appRoute, path: "/firewall", component: FirewallPage });
const ipsRoute = createRoute({ getParentRoute: () => appRoute, path: "/ips", component: IpsPage });
const alertsRoute = createRoute({ getParentRoute: () => appRoute, path: "/alerts", component: AlertsPage });
const siteRoute = createRoute({ getParentRoute: () => appRoute, path: "/site", component: SitePage });
const brandingRoute = createRoute({ getParentRoute: () => appRoute, path: "/branding", component: BrandingPage });
const usageRoute = createRoute({ getParentRoute: () => appRoute, path: "/usage", component: UsagePage });
const auditRoute = createRoute({ getParentRoute: () => appRoute, path: "/audit", component: AuditPage });
const apiDocsRoute = createRoute({ getParentRoute: () => appRoute, path: "/api-docs", component: ApiExplorerPage });
const resellersRoute = createRoute({ getParentRoute: () => appRoute, path: "/resellers", component: ResellersPage });
const messagesRoute = createRoute({ getParentRoute: () => appRoute, path: "/messages", component: MessagesPage });
const sessionsRoute = createRoute({ getParentRoute: () => appRoute, path: "/sessions", component: SessionsPage });

const routeTree = rootRoute.addChildren([
  loginRoute,
  resetRoute,
  verifyEmailRoute,
  storeRoute,
  archiveRoute,
  supportRoute,
  appRoute.addChildren([
    dashboardRoute, securityRoute, packagesRoute, packageEditRoute, featureListsRoute,
    accountsRoute, accountNewRoute, accountRoute, domainsRoute,
    zonesRoute, dnsSettingsRoute, dnsProvidersRoute, pluginsRoute, pluginFrameRoute, dbServersRoute, nodesRoute, dnsClusterRoute, zoneRoute, sslRoute, databasesRoute, emailRoute, filesRoute, ftpRoute, cronRoute, sshRoute, statsRoute, backupsRoute, servicesRoute, rootTerminalRoute, devToolsRoute, gitRoute, appsRoute, installerRoute, wordpressRoute, importRoute, transferRoute, wafRoute, redisRoute, malwareRoute, advisorRoute, resourcesRoute, resellerDnsTemplateRoute, staffRoute, ssoRoute, ticketsRoute, mofhRoute, billingRoute, myPlanRoute, webhooksRoute, teamRoute, ddnsRoute, jobsRoute, sessionsRoute, messagesRoute, resellersRoute, firewallRoute, ipsRoute, alertsRoute, brandingRoute, siteRoute, usageRoute, auditRoute, apiDocsRoute, settingsRoute,
  ]),
]);

export const router = createRouter({ routeTree });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
