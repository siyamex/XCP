import { createRootRoute, createRoute, createRouter, lazyRouteComponent, Outlet } from "@tanstack/react-router";
import { AppLayout } from "./components/AppLayout";
import { DashboardPage } from "./pages/DashboardPage";
import { LoginPage } from "./pages/LoginPage";
import { BrandingEffects } from "./branding";

// A page is fetched when it is first opened, so that the first load stays small.
const AccountCreatePage = lazyRouteComponent(() => import("./pages/AccountsPage"), "AccountCreatePage");
const AccountDetailPage = lazyRouteComponent(() => import("./pages/AccountsPage"), "AccountDetailPage");
const AccountsPage = lazyRouteComponent(() => import("./pages/AccountsPage"), "AccountsPage");
const DnsSettingsPage = lazyRouteComponent(() => import("./pages/DnsPage"), "DnsSettingsPage");
const ZonePage = lazyRouteComponent(() => import("./pages/DnsPage"), "ZonePage");
const ZonesPage = lazyRouteComponent(() => import("./pages/DnsPage"), "ZonesPage");
const MyDomainsPage = lazyRouteComponent(() => import("./pages/DomainsPage"), "MyDomainsPage");
const FeatureListsPage = lazyRouteComponent(() => import("./pages/FeatureListsPage"), "FeatureListsPage");
const PackageEditPage = lazyRouteComponent(() => import("./pages/PackagesPage"), "PackageEditPage");
const PackagesPage = lazyRouteComponent(() => import("./pages/PackagesPage"), "PackagesPage");
const SecurityPage = lazyRouteComponent(() => import("./pages/SecurityPage"), "SecurityPage");
const SslPage = lazyRouteComponent(() => import("./pages/SslPage"), "SslPage");
const DatabasesPage = lazyRouteComponent(() => import("./pages/DatabasesPage"), "DatabasesPage");
const EmailPage = lazyRouteComponent(() => import("./pages/EmailPage"), "EmailPage");
const FilesPage = lazyRouteComponent(() => import("./pages/FilesPage"), "FilesPage");
const CronPage = lazyRouteComponent(() => import("./pages/CronPage"), "CronPage");
const SshPage = lazyRouteComponent(() => import("./pages/SshPage"), "SshPage");
const BackupsPage = lazyRouteComponent(() => import("./pages/BackupsPage"), "BackupsPage");
const FtpPage = lazyRouteComponent(() => import("./pages/FtpPage"), "FtpPage");
const FirewallPage = lazyRouteComponent(() => import("./pages/FirewallPage"), "FirewallPage");
const IpsPage = lazyRouteComponent(() => import("./pages/IpsPage"), "IpsPage");
const AlertsPage = lazyRouteComponent(() => import("./pages/AlertsPage"), "AlertsPage");
const BrandingPage = lazyRouteComponent(() => import("./pages/BrandingPage"), "BrandingPage");
const AuditPage = lazyRouteComponent(() => import("./pages/AuditPage"), "AuditPage");
const UsagePage = lazyRouteComponent(() => import("./pages/UsagePage"), "UsagePage");
const ApiExplorerPage = lazyRouteComponent(() => import("./pages/ApiExplorerPage"), "ApiExplorerPage");
const ResellersPage = lazyRouteComponent(() => import("./pages/ResellerPages"), "ResellersPage");
const MessagesPage = lazyRouteComponent(() => import("./pages/MessagesPage"), "MessagesPage");
const SettingsPage = lazyRouteComponent(() => import("./pages/SettingsPage"), "SettingsPage");
const DevToolsPage = lazyRouteComponent(() => import("./pages/DevToolsPage"), "DevToolsPage");
const GitPage = lazyRouteComponent(() => import("./pages/GitPage"), "GitPage");
const AppsPage = lazyRouteComponent(() => import("./pages/AppsPage"), "AppsPage");
const InstallerPage = lazyRouteComponent(() => import("./pages/InstallerPage"), "InstallerPage");
const WordPressPage = lazyRouteComponent(() => import("./pages/WordPressPage"), "WordPressPage");
const ImportPage = lazyRouteComponent(() => import("./pages/ImportPage"), "ImportPage");
const TransferPage = lazyRouteComponent(() => import("./pages/TransferPage"), "TransferPage");
const WAFPage = lazyRouteComponent(() => import("./pages/WAFPage"), "WAFPage");
const RedisPage = lazyRouteComponent(() => import("./pages/RedisPage"), "RedisPage");
const MalwarePage = lazyRouteComponent(() => import("./pages/MalwarePage"), "MalwarePage");
const AdvisorPage = lazyRouteComponent(() => import("./pages/AdvisorPage"), "AdvisorPage");
const TicketsPage = lazyRouteComponent(() => import("./pages/TicketsPage"), "TicketsPage");
const WebhooksPage = lazyRouteComponent(() => import("./pages/WebhooksPage"), "WebhooksPage");
const MofhPage = lazyRouteComponent(() => import("./pages/MofhPage"), "MofhPage");
const BillingPage = lazyRouteComponent(() => import("./pages/BillingPage"), "BillingPage");
const MyPlanPage = lazyRouteComponent(() => import("./pages/MyPlanPage"), "MyPlanPage");
const SitePage = lazyRouteComponent(() => import("./pages/SitePage"), "SitePage");
const StorePage = lazyRouteComponent(() => import("./pages/StorePage"), "StorePage");
const PublicArchivePage = lazyRouteComponent(() => import("./pages/PublicArchivePage"), "PublicArchivePage");
const DnsClusterPage = lazyRouteComponent(() => import("./pages/DnsClusterPage"), "DnsClusterPage");
const DnsProvidersPage = lazyRouteComponent(() => import("./pages/DnsProvidersPage"), "DnsProvidersPage");
const DbServersPage = lazyRouteComponent(() => import("./pages/DbServersPage"), "DbServersPage");
const NodesPage = lazyRouteComponent(() => import("./pages/NodesPage"), "NodesPage");
const PluginFramePage = lazyRouteComponent(() => import("./pages/PluginFramePage"), "PluginFramePage");
const MarketplacePage = lazyRouteComponent(() => import("./pages/PluginsPage"), "MarketplacePage");
const SsoPage = lazyRouteComponent(() => import("./pages/SsoPage"), "SsoPage");
const StaffPage = lazyRouteComponent(() => import("./pages/StaffPage"), "StaffPage");
const SupportRedeemPage = lazyRouteComponent(() => import("./pages/SupportRedeemPage"), "SupportRedeemPage");
const ResellerDnsTemplatePage = lazyRouteComponent(() => import("./pages/ResellerDnsTemplatePage"), "ResellerDnsTemplatePage");
const ResourcesPage = lazyRouteComponent(() => import("./pages/ResourcesPage"), "ResourcesPage");
const TeamPage = lazyRouteComponent(() => import("./pages/TeamPage"), "TeamPage");
const DdnsPage = lazyRouteComponent(() => import("./pages/DdnsPage"), "DdnsPage");
const RootTerminalPage = lazyRouteComponent(() => import("./pages/RootTerminalPage"), "RootTerminalPage");
const JobsPage = lazyRouteComponent(() => import("./pages/ServerPages"), "JobsPage");
const ServicesPage = lazyRouteComponent(() => import("./pages/ServerPages"), "ServicesPage");
const SessionsPage = lazyRouteComponent(() => import("./pages/ServerPages"), "SessionsPage");
const StatsPage = lazyRouteComponent(() => import("./pages/StatsPage"), "StatsPage");
const ResetPasswordPage = lazyRouteComponent(() => import("./pages/ResetPasswordPage"), "ResetPasswordPage");
const VerifyEmailPage = lazyRouteComponent(() => import("./pages/VerifyEmailPage"), "VerifyEmailPage");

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

export const router = createRouter({ routeTree, defaultPreload: "intent" });

declare module "@tanstack/react-router" {
  interface Register {
    router: typeof router;
  }
}
