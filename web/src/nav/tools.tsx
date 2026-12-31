import type { LucideIcon } from "lucide-react";
import {
  Archive, House, Cloud, CreditCard, LifeBuoy, Webhook, Languages, BarChart3, Boxes, Bug, Bell, Download, BrickWall, Briefcase, CalendarClock, ClipboardCheck, Clock, CloudUpload, Code2, Cpu, Database,
  DatabaseZap, FileCode2, Filter, FolderLock, FolderOpen, Forward, Gauge, GitBranch, Globe, HardDrive, History, Inbox, KeyRound,
  ListChecks, ListTodo, Lock, Mails, Megaphone, MonitorSmartphone, SquareTerminal, Network, Package, Palette, PlusCircle, Puzzle, RefreshCw,
  Reply, Route, ScrollText, Server, ServerCog, Settings, ShieldAlert, ShieldCheck, SlidersHorizontal, Smartphone,
  Terminal, Timer, Upload, UserCog, UserPlus, Users, Wifi, Wrench,
} from "lucide-react";

/** One tile: a page of the panel, or a card on it (hash). */
export type Tool = {
  key: string; // label: tools.items.<key>
  page?: string; // this card stands for its whole page in the sidebar; label: tools.items.<page>
  to: string;
  hash?: string;
  icon: LucideIcon;
  color: Color;
  keywords?: string; // more words the search finds it by
};

/** A section of tiles. */
export type ToolGroup = { key: string; icon: LucideIcon; color: Color; tools: Tool[] };

/** Light tints for icon tiles on white cards (literal classes, so Tailwind keeps them). */
export const colors = {
  orange: "bg-orange-50 text-orange-500 ring-orange-100 dark:bg-orange-400/15 dark:text-orange-300 dark:ring-orange-400/20",
  amber: "bg-amber-50 text-amber-500 ring-amber-100 dark:bg-amber-400/15 dark:text-amber-300 dark:ring-amber-400/20",
  blue: "bg-sky-50 text-sky-500 ring-sky-100 dark:bg-sky-400/15 dark:text-sky-300 dark:ring-sky-400/20",
  indigo: "bg-indigo-50 text-indigo-500 ring-indigo-100 dark:bg-indigo-400/15 dark:text-indigo-300 dark:ring-indigo-400/20",
  violet: "bg-violet-50 text-violet-500 ring-violet-100 dark:bg-violet-400/15 dark:text-violet-300 dark:ring-violet-400/20",
  pink: "bg-pink-50 text-pink-500 ring-pink-100 dark:bg-pink-400/15 dark:text-pink-300 dark:ring-pink-400/20",
  red: "bg-rose-50 text-rose-500 ring-rose-100 dark:bg-rose-400/15 dark:text-rose-300 dark:ring-rose-400/20",
  green: "bg-emerald-50 text-emerald-500 ring-emerald-100 dark:bg-emerald-400/15 dark:text-emerald-300 dark:ring-emerald-400/20",
  teal: "bg-teal-50 text-teal-500 ring-teal-100 dark:bg-teal-400/15 dark:text-teal-300 dark:ring-teal-400/20",
  cyan: "bg-cyan-50 text-cyan-500 ring-cyan-100 dark:bg-cyan-400/15 dark:text-cyan-300 dark:ring-cyan-400/20",
  lime: "bg-lime-50 text-lime-600 ring-lime-100 dark:bg-lime-400/15 dark:text-lime-300 dark:ring-lime-400/20",
  slate: "bg-slate-100 text-slate-500 ring-slate-200 dark:bg-slate-400/15 dark:text-slate-300 dark:ring-slate-400/20",
} as const;

/** The same colours for the navy sidebar: a light icon on a faint tint. */
export const navColors: Record<keyof typeof colors, string> = {
  orange: "bg-orange-400/15 text-orange-300",
  amber: "bg-amber-400/15 text-amber-300",
  blue: "bg-sky-400/15 text-sky-300",
  indigo: "bg-indigo-400/15 text-indigo-300",
  violet: "bg-violet-400/15 text-violet-300",
  pink: "bg-pink-400/15 text-pink-300",
  red: "bg-rose-400/15 text-rose-300",
  green: "bg-emerald-400/15 text-emerald-300",
  teal: "bg-teal-400/15 text-teal-300",
  cyan: "bg-cyan-400/15 text-cyan-300",
  lime: "bg-lime-400/15 text-lime-300",
  slate: "bg-slate-400/15 text-slate-300",
};

/** Just the icon's colour on the navy sidebar, for the small links. */
export const navText: Record<keyof typeof colors, string> = {
  orange: "text-orange-300", amber: "text-amber-300", blue: "text-sky-300", indigo: "text-indigo-300", violet: "text-violet-300", pink: "text-pink-300",
  red: "text-rose-300", green: "text-emerald-300", teal: "text-teal-300", cyan: "text-cyan-300", lime: "text-lime-300", slate: "text-slate-300",
};
export type Color = keyof typeof colors;

const user: ToolGroup[] = [
  {
    key: "domains", icon: Globe, color: "blue", tools: [
      { key: "domains", page: "domains", to: "/domains", hash: "domains", icon: Globe, color: "blue", keywords: "website site addon" },
      { key: "addDomain", to: "/domains", hash: "add-domain", icon: PlusCircle, color: "green", keywords: "subdomain alias parked addon" },
      { key: "installer", to: "/installer", icon: Download, color: "blue", keywords: "website make build site install wordpress cms blog app installer one click softaculous" },
      { key: "wordpress", to: "/wordpress", icon: Globe, color: "indigo", keywords: "wordpress wp plugins themes update maintenance debug password search replace staging" },
      { key: "redirects", to: "/domains", hash: "redirects", icon: Forward, color: "cyan", keywords: "301 302 redirect url" },
      { key: "webSettings", to: "/domains", hash: "web", icon: SlidersHorizontal, color: "violet", keywords: "https hsts error pages cache gzip hotlink ip block index" },
      { key: "maintenance", to: "/domains", hash: "maintenance", icon: Wrench, color: "amber", keywords: "maintenance mode offline closed back soon 503 under construction update site down" },
      { key: "preview", to: "/domains", hash: "preview", icon: Globe, color: "cyan", keywords: "preview temporary url test site before dns points hosts file" },
      { key: "envVars", to: "/domains", hash: "env", icon: KeyRound, color: "teal", keywords: "environment variables env secrets api key database password config getenv setenv" },
      { key: "php", to: "/domains", hash: "php", icon: FileCode2, color: "indigo", keywords: "php version ini memory_limit" },
      { key: "phpExtensions", to: "/domains", hash: "php-extensions", icon: FileCode2, color: "violet", keywords: "php extension module imagick redis gd intl calendar load enable disable" },
      { key: "protected", to: "/domains", hash: "protected", icon: FolderLock, color: "amber", keywords: "password protect directory privacy htpasswd" },
      { key: "dns", to: "/dns", icon: Network, color: "teal", keywords: "zone records mx txt cname a" },
      { key: "ddns", to: "/ddns", icon: Network, color: "teal", keywords: "dynamic dns ddns dyndns changing ip address home server router camera token update" },
      { key: "ssl", to: "/ssl", icon: Lock, color: "green", keywords: "https certificate letsencrypt tls csr" },
    ],
  },
  {
    key: "email", icon: Mails, color: "orange", tools: [
      { key: "mailboxes", page: "email", to: "/email", hash: "mailboxes", icon: Mails, color: "orange", keywords: "email accounts mailbox quota password" },
      { key: "webmail", to: "/email", hash: "mailboxes", icon: Inbox, color: "amber", keywords: "roundcube read mail" },
      { key: "forwarders", to: "/email", hash: "forwarders", icon: Forward, color: "cyan", keywords: "alias redirect pipe" },
      { key: "autoresponders", to: "/email", hash: "mailboxes", icon: Reply, color: "violet", keywords: "vacation away out of office" },
      { key: "spam", to: "/email", hash: "spam", icon: ShieldAlert, color: "red", keywords: "junk block allow list rspamd" },
      { key: "filters", to: "/email", hash: "filters", icon: Filter, color: "indigo", keywords: "sieve rules sort folder" },
      { key: "deliveries", to: "/email", hash: "deliveries", icon: Route, color: "teal", keywords: "track delivery log bounced" },
      { key: "mailClients", to: "/email", hash: "clients", icon: Smartphone, color: "slate", keywords: "outlook thunderbird iphone imap smtp settings" },
      { key: "calendar", to: "/email", hash: "calendar", icon: CalendarClock, color: "teal", keywords: "calendar contacts caldav carddav address book events sync phone" },
      { key: "mailImport", to: "/email", hash: "import", icon: Upload, color: "orange", keywords: "import csv bulk many mailboxes forwarders spreadsheet migrate" },
    ],
  },
  {
    key: "files", icon: FolderOpen, color: "amber", tools: [
      { key: "fileManager", to: "/files", icon: FolderOpen, color: "amber", keywords: "upload edit zip extract permissions trash" },
      { key: "webDisk", to: "/files", hash: "webdisk", icon: HardDrive, color: "cyan", keywords: "webdav web disk map network drive finder explorer cyberduck rclone dav" },
      { key: "ftp", to: "/ftp", icon: Upload, color: "blue", keywords: "ftps filezilla login" },
      { key: "backups", to: "/backups", icon: Archive, color: "green", keywords: "backup download" },
      { key: "restoreFiles", to: "/backups", icon: History, color: "violet", keywords: "restore file folder database backup" },
    ],
  },
  {
    key: "databases", icon: Database, color: "green", tools: [
      { key: "databaseWizard", to: "/databases", hash: "wizard", icon: DatabaseZap, color: "orange", keywords: "create mysql mariadb" },
      { key: "databases", page: "databases", to: "/databases", hash: "databases", icon: Database, color: "green", keywords: "mysql mariadb phpmyadmin" },
      { key: "redis", to: "/redis", icon: DatabaseZap, color: "red", keywords: "redis memcached cache object cache wordpress memory" },
      { key: "databaseUsers", to: "/databases", hash: "users", icon: UserCog, color: "indigo", keywords: "mysql user privileges grant" },
      { key: "remoteDatabases", to: "/databases", hash: "remote", icon: Wifi, color: "cyan", keywords: "remote mysql host access" },
    ],
  },
  {
    key: "advanced", icon: Wrench, color: "violet", tools: [
      { key: "cron", to: "/cron", icon: Clock, color: "violet", keywords: "schedule task crontab" },
      { key: "sshKeys", page: "ssh", to: "/ssh", hash: "keys", icon: KeyRound, color: "amber", keywords: "ssh key authorized" },
      { key: "terminal", to: "/ssh", hash: "terminal", icon: Terminal, color: "slate", keywords: "shell console command line" },
      { key: "devtools", to: "/devtools", icon: Code2, color: "green", keywords: "composer wp-cli wordpress php dependencies update" },
      { key: "git", to: "/git", icon: GitBranch, color: "orange", keywords: "git deploy github gitlab webhook repository push" },
      { key: "apps", to: "/apps", icon: Boxes, color: "green", keywords: "node nodejs npm express python django flask fastapi wsgi asgi gunicorn uvicorn app" },
    ],
  },
  {
    key: "stats", icon: BarChart3, color: "cyan", tools: [
      { key: "bandwidth", page: "stats", to: "/stats", hash: "bandwidth", icon: BarChart3, color: "cyan", keywords: "traffic usage disk" },
      { key: "visitors", to: "/stats", hash: "visitors", icon: Users, color: "pink", keywords: "goaccess analytics visits" },
      { key: "logs", to: "/stats", hash: "logs", icon: ScrollText, color: "slate", keywords: "access error php slow log" },
      { key: "resourceUse", to: "/resources", icon: Cpu, color: "violet", keywords: "cpu memory ram processes limits graph usage throttled oom" },
    ],
  },
  {
    key: "security", icon: ShieldCheck, color: "red", tools: [
      { key: "waf", to: "/waf", icon: ShieldAlert, color: "amber", keywords: "waf modsecurity firewall owasp crs attack sql injection xss" },
      { key: "malware", to: "/malware", icon: Bug, color: "red", keywords: "malware virus clamav scan quarantine infected web shell" },
    ],
  },
  {
    key: "account", icon: UserCog, color: "blue", tools: [
      { key: "myPlan", to: "/my-plan", icon: CreditCard, color: "green", keywords: "billing plan subscription renew renewal receipts invoice payment paid until" },
      { key: "tickets", to: "/tickets", icon: LifeBuoy, color: "orange", keywords: "support tickets help contact messages inbox reseller admin escalate" },
      { key: "team", to: "/team", icon: Users, color: "violet", keywords: "sub-users team members staff colleagues limited logins permissions invite" },
      { key: "password", to: "/account/security", hash: "password", icon: KeyRound, color: "red", keywords: "change password" },
      { key: "twofa", page: "mySignIn", to: "/account/security", hash: "twofa", icon: ShieldCheck, color: "green", keywords: "2fa totp authenticator passkey" },
      { key: "sessions", to: "/account/security", hash: "sessions", icon: MonitorSmartphone, color: "blue", keywords: "signed in devices logout" },
      { key: "apiTokens", to: "/account/security", hash: "tokens", icon: Code2, color: "indigo", keywords: "api token automation" },
    ],
  },
];

const reseller: ToolGroup[] = [
  {
    key: "accounts", icon: Users, color: "blue", tools: [
      { key: "accounts", to: "/accounts", icon: Users, color: "blue", keywords: "customers list suspend" },
      { key: "newAccount", to: "/accounts/new", icon: UserPlus, color: "green", keywords: "create customer" },
      { key: "packages", to: "/packages", icon: Package, color: "amber", keywords: "plans limits" },
      { key: "installer", to: "/installer", icon: Download, color: "blue", keywords: "install wordpress cms blog app installer one click softaculous customers" },
      { key: "featureLists", to: "/feature-lists", icon: ListChecks, color: "teal", keywords: "features subset plan own lists" },
      { key: "usage", to: "/usage", icon: Gauge, color: "red", keywords: "over quota bandwidth disk" },
      { key: "messages", to: "/messages", icon: Megaphone, color: "pink", keywords: "announce email customers" },
      { key: "ips", to: "/ips", icon: Network, color: "teal", keywords: "ip address dedicated delegated" },
      { key: "backups", to: "/backups", icon: Archive, color: "green", keywords: "backup customers remote sftp s3 schedule destination restore" },
      { key: "tickets", to: "/tickets", icon: LifeBuoy, color: "orange", keywords: "support tickets help contact messages inbox reseller admin escalate" },
    ],
  },
  {
    key: "business", icon: CreditCard, color: "green", tools: [
      { key: "billing", to: "/billing", icon: CreditCard, color: "green", keywords: "store shop billing orders stripe payments sell packages checkout storefront invoices" },
      { key: "billingModules", to: "/plugins", hash: "modules", icon: CreditCard, color: "cyan", keywords: "whmcs fossbilling reseller api module download connect billing system integration" },
      { key: "marketplace", to: "/plugins", icon: Puzzle, color: "violet", keywords: "marketplace plugin extension add-on addon module store browse install" },
      { key: "webhooks", to: "/webhooks", icon: Webhook, color: "violet", keywords: "webhook api events notify billing integration callback signed post" },
      { key: "develop", to: "/plugins", hash: "develop", icon: Code2, color: "green", keywords: "developer guide write plugin module contribute sdk" },
    ],
  },
  {
    key: "customization", icon: Palette, color: "pink", tools: [
      { key: "homePage", to: "/site", icon: House, color: "teal", keywords: "home page website landing theme prices status page builder front" },
      { key: "homeThemes", to: "/site", hash: "themes", icon: Palette, color: "pink", keywords: "theme design template look style colours website home page" },
      { key: "branding", to: "/branding", icon: Palette, color: "pink", keywords: "logo colour white label" },
      { key: "dnsTemplate", to: "/dns-template", icon: Route, color: "cyan", keywords: "dns zone template default records spf mx new domains customers nameservers custom private branded ns1 ns2" },
    ],
  },
  {
    key: "security", icon: ShieldCheck, color: "red", tools: [
      { key: "twofa", page: "mySignIn", to: "/account/security", hash: "twofa", icon: ShieldCheck, color: "green", keywords: "2fa totp passkey" },
      { key: "password", to: "/account/security", hash: "password", icon: KeyRound, color: "red" },
      { key: "apiTokens", to: "/account/security", hash: "tokens", icon: Code2, color: "indigo", keywords: "api token" },
    ],
  },
];

const admin: ToolGroup[] = [
  {
    key: "accounts", icon: Users, color: "blue", tools: [
      { key: "accounts", to: "/accounts", icon: Users, color: "blue", keywords: "list suspend terminate move owner" },
      { key: "newAccount", to: "/accounts/new", icon: UserPlus, color: "green", keywords: "create" },
      { key: "packages", to: "/packages", icon: Package, color: "amber", keywords: "plans limits skeleton" },
      { key: "resellers", to: "/resellers", icon: Briefcase, color: "violet" },
      { key: "installer", to: "/installer", icon: Download, color: "blue", keywords: "install wordpress cms blog app installer one click softaculous customers" },
      { key: "featureLists", to: "/feature-lists", icon: ListChecks, color: "teal" },
      { key: "usage", to: "/usage", icon: Gauge, color: "red", keywords: "over quota bandwidth disk traffic" },
      { key: "resourceUse", to: "/resources", icon: Cpu, color: "violet", keywords: "cpu memory ram processes limits graph usage throttled oom busiest accounts" },
      { key: "messages", to: "/messages", icon: Megaphone, color: "pink", keywords: "announcements notices" },
      { key: "tickets", to: "/tickets", icon: LifeBuoy, color: "orange", keywords: "support tickets help contact messages inbox reseller admin escalate" },
      { key: "transfers", to: "/transfers", icon: Network, color: "indigo", keywords: "transfer migrate migration cpanel ssh remote server whm move" },
      { key: "imports", to: "/imports", icon: CloudUpload, color: "cyan", keywords: "import migrate migration cpanel cpmove directadmin hestia hestiacp vesta cyberpanel transfer move backup" },
    ],
  },
  {
    key: "business", icon: CreditCard, color: "green", tools: [
      { key: "billing", to: "/billing", icon: CreditCard, color: "green", keywords: "store shop billing orders stripe payments sell packages checkout storefront invoices" },
      { key: "freeSubdomains", to: "/billing", hash: "domains", icon: Globe, color: "blue", keywords: "free subdomain offer own domain wildcard names customers search available" },
      { key: "mofh", to: "/mofh", icon: CloudUpload, color: "indigo", keywords: "myownfreehost mofh ifastnet free hosting reseller vpanel api accounts remote" },
      { key: "marketplace", to: "/plugins", icon: Puzzle, color: "violet", keywords: "marketplace plugin extension add-on addon module store browse install" },
      { key: "registrars", to: "/plugins", hash: "connect", icon: Globe, color: "blue", keywords: "domain registrar register namecheap name.com openprovider porkbun spaceship payment gateway stripe paypal mollie razorpay connect" },
      { key: "billingModules", to: "/plugins", hash: "modules", icon: CreditCard, color: "cyan", keywords: "whmcs fossbilling reseller api module download connect billing system integration" },
      { key: "uploadPlugin", to: "/plugins", hash: "upload", icon: Upload, color: "violet", keywords: "plugin upload own bundle update enable disable uninstall installed" },
      { key: "webhooks", to: "/webhooks", icon: Webhook, color: "violet", keywords: "webhook api events notify billing integration callback signed post" },
      { key: "develop", to: "/plugins", hash: "develop", icon: Code2, color: "green", keywords: "developer guide write plugin module contribute sdk" },
    ],
  },
  {
    key: "server", icon: Server, color: "indigo", tools: [
      { key: "serverSettings", to: "/settings", icon: Settings, color: "slate", keywords: "hostname setup global" },
      { key: "services", to: "/services", icon: ServerCog, color: "indigo", keywords: "restart apache postfix dovecot mariadb" },
      { key: "rootTerminal", to: "/server/terminal", icon: SquareTerminal, color: "slate", keywords: "root shell console ssh bash" },
      { key: "autoRestarts", to: "/services", hash: "restarts", icon: RefreshCw, color: "teal", keywords: "service monitor chkservd auto restart watchdog" },
      { key: "ips", to: "/ips", icon: Network, color: "teal", keywords: "ip address dedicated" },
      { key: "webServer", to: "/settings", hash: "webserver", icon: Globe, color: "blue", keywords: "apache http2 keep-alive gzip headers php-fpm pool workers" },
      { key: "webStatus", to: "/services", hash: "webstatus", icon: Gauge, color: "green", keywords: "apache requests workers traffic top sites mod_status" },
      { key: "logRotation", to: "/settings", hash: "logs", icon: ScrollText, color: "slate", keywords: "logrotate journal logs retention" },
      { key: "customDirectives", to: "/settings", hash: "includes", icon: Code2, color: "violet", keywords: "apache include directives template override vhost" },
      { key: "configOverrides", to: "/settings", hash: "overrides", icon: Code2, color: "slate", keywords: "ssh sshd dovecot php ini override drop-in config file editor custom settings" },
      { key: "languages", to: "/settings", hash: "languages", icon: Languages, color: "blue", keywords: "translation locale language translate i18n" },
      { key: "hooks", to: "/settings", hash: "hooks", icon: Code2, color: "indigo", keywords: "hook script pre post billing block create suspend terminate event" },
      { key: "phpSettings", to: "/settings", hash: "php", icon: FileCode2, color: "violet", keywords: "php.ini version opcache" },
      { key: "timeResolvers", to: "/settings", hash: "hostnet", icon: Timer, color: "cyan", keywords: "ntp time dns resolver" },
      { key: "jobs", to: "/jobs", icon: ListTodo, color: "amber", keywords: "task queue" },
      { key: "updates", to: "/settings", hash: "updates", icon: RefreshCw, color: "green", keywords: "upgrade version" },
      { key: "overview", to: "/", hash: "overview", icon: Cpu, color: "blue", keywords: "cpu memory load disk processes" },
    ],
  },
  {
    key: "services", icon: Globe, color: "cyan", tools: [
      { key: "dns", to: "/dns", icon: Globe, color: "cyan", keywords: "zones powerdns" },
      { key: "dnsSettings", to: "/dns/settings", icon: Network, color: "teal", keywords: "nameservers template" },
      { key: "dnsCluster", to: "/dns/cluster", icon: Network, color: "cyan", keywords: "secondary dns cluster axfr notify slave nameserver replicate powerdns bind" },
      { key: "dnsProviders", to: "/dns/providers", icon: Cloud, color: "orange", keywords: "cloudflare external dns provider backend mirror route53 secondary" },
      { key: "ssl", to: "/ssl", icon: Lock, color: "green", keywords: "certificates letsencrypt" },
      { key: "sslStorage", to: "/ssl", hash: "storage", icon: KeyRound, color: "amber", keywords: "certificate store wildcard install any domain" },
      { key: "tlsSettings", to: "/ssl", hash: "tls", icon: ShieldCheck, color: "green", keywords: "tls protocol cipher hsts ocsp stapling" },
      { key: "databaseServer", to: "/databases", icon: Database, color: "orange", keywords: "mariadb mysql" },
      { key: "dbProcesses", to: "/databases", hash: "processes", icon: ListTodo, color: "red", keywords: "mariadb mysql processlist kill query slow query log long running stuck connections" },
      { key: "nodes", to: "/nodes", icon: Network, color: "teal", keywords: "node nodes multi server fleet cluster remote agent place account web hosting" },
      { key: "dbServers", to: "/db-servers", icon: Server, color: "orange", keywords: "external remote database server mariadb mysql host profile new accounts default managed" },
      { key: "mariadbSettings", to: "/databases", hash: "tuning", icon: SlidersHorizontal, color: "orange", keywords: "mariadb mysql my.cnf tuning buffer pool connections" },
      { key: "mailServer", to: "/email", icon: Mails, color: "pink", keywords: "postfix queue holds spam" },
      { key: "mailStats", to: "/email", hash: "mail-stats", icon: BarChart3, color: "cyan", keywords: "mail statistics sent received rejected bounced top senders domains" },
      { key: "mailTrace", to: "/email", hash: "mail-trace", icon: Route, color: "amber", keywords: "mail troubleshooter trace route address why not delivered mx forwarder" },
      { key: "mailPermissions", to: "/email", hash: "mail-permissions", icon: Wrench, color: "slate", keywords: "mail permissions repair owner chmod chown dovecot permission denied maildir" },
      { key: "antivirus", to: "/email", hash: "antivirus", icon: ShieldAlert, color: "red", keywords: "clamav virus malware scan freshclam" },
    ],
  },
  {
    key: "security", icon: ShieldCheck, color: "red", tools: [
      { key: "firewall", to: "/firewall", icon: BrickWall, color: "red", keywords: "nftables ban block ports" },
      { key: "waf", to: "/waf", icon: ShieldAlert, color: "amber", keywords: "waf modsecurity owasp crs web application firewall log" },
      { key: "malware", to: "/malware", icon: Bug, color: "red", keywords: "malware virus clamav scan quarantine infected accounts" },
      { key: "sso", to: "/sso", icon: KeyRound, color: "indigo", keywords: "sso oidc openid google microsoft keycloak single sign-on login identity provider admin" },
      { key: "staff", to: "/staff", icon: UserCog, color: "violet", keywords: "staff support helpdesk limited admin team permissions areas" },
      { key: "advisor", to: "/advisor", icon: ClipboardCheck, color: "orange", keywords: "security advisor audit weak settings ssh root relay php eol hardening checklist" },
      { key: "countryBlocking", to: "/firewall", hash: "countries", icon: Globe, color: "orange", keywords: "geoip country block allow nations" },
      { key: "smtpRestrict", to: "/firewall", hash: "smtp", icon: Mails, color: "pink", keywords: "port 25 smtp outgoing spam block scripts" },
      { key: "alerts", to: "/alerts", icon: Bell, color: "amber", keywords: "notifications warnings" },
      { key: "audit", to: "/audit", icon: ScrollText, color: "slate", keywords: "log history who" },
      { key: "rootAccess", to: "/settings", hash: "root", icon: KeyRound, color: "orange", keywords: "root password ssh keys" },
      { key: "allSessions", to: "/sessions", icon: MonitorSmartphone, color: "blue", keywords: "signed in logins" },
      { key: "twofa", page: "mySignIn", to: "/account/security", hash: "twofa", icon: ShieldCheck, color: "green", keywords: "2fa passkey my password" },
    ],
  },
  {
    key: "backups", icon: Archive, color: "green", tools: [
      { key: "backupReport", page: "backups", to: "/backups", hash: "report", icon: ClipboardCheck, color: "green", keywords: "failed stale" },
      { key: "backupSchedule", to: "/backups", hash: "schedule", icon: CalendarClock, color: "blue", keywords: "daily weekly retention" },
      { key: "systemBackups", to: "/backups", hash: "system", icon: HardDrive, color: "indigo", keywords: "panel database configuration" },
      { key: "destinations", to: "/backups", hash: "destinations", icon: CloudUpload, color: "cyan", keywords: "sftp s3 remote" },
      { key: "removedAccounts", to: "/backups", hash: "removed", icon: History, color: "violet", keywords: "restore terminated" },
    ],
  },
  {
    key: "customization", icon: Palette, color: "pink", tools: [
      { key: "homePage", to: "/site", icon: House, color: "teal", keywords: "home page website landing theme prices status page builder front" },
      { key: "homeThemes", to: "/site", hash: "themes", icon: Palette, color: "pink", keywords: "theme design template look style colours website home page" },
      { key: "branding", to: "/branding", icon: Palette, color: "pink", keywords: "logo white label css email templates" },
      { key: "apiDocs", to: "/api-docs", icon: Code2, color: "indigo", keywords: "openapi rest endpoints" },
      { key: "apiTokens", to: "/account/security", hash: "tokens", icon: KeyRound, color: "amber", keywords: "token automation" },
    ],
  },
];

/**
 * The area of the panel a page belongs to, for a sub-user (ADR-0069); the
 * server decides what a sub-user may do, this only keeps the menu to what
 * will work. "" is a page every sub-user has (their own sign-in settings);
 * undefined is a page no sub-user has.
 */
const pageAreas: Record<string, string> = {
  "/email": "email", "/dns": "dns", "/ddns": "dns", "/domains": "websites", "/ssl": "websites", "/waf": "websites",
  "/databases": "databases", "/redis": "databases", "/files": "files", "/ftp": "ftp", "/backups": "backups",
  "/cron": "cron", "/ssh": "ssh", "/git": "apps", "/installer": "apps", "/wordpress": "apps", "/apps": "apps",
  "/devtools": "apps", "/stats": "stats", "/resources": "stats", "/malware": "security", "/account/security": "",
};

/** The staff area of each admin page (ADM-RSL-07): what the server lets a staff login use. */
const staffPageAreas: Record<string, string> = {
  "/accounts": "accounts", "/accounts/new": "accounts", "/packages": "accounts", "/feature-lists": "accounts", "/usage": "accounts",
  "/dns": "dns", "/dns/settings": "dns", "/email": "mail", "/databases": "databases",
  "/services": "monitoring", "/jobs": "monitoring", "/audit": "monitoring", "/account/security": "",
  "/billing": "billing",
};

/** Whether a staff login with these areas has a page. */
export function staffHas(areas: readonly string[], to: string): boolean {
  const area = staffPageAreas[to];
  return area !== undefined && (area === "" || areas.includes(area));
}

/** Whether a sub-user with these areas has a page. */
export function subUserHas(permissions: readonly string[], to: string): boolean {
  const area = pageAreas[to];
  return area !== undefined && (area === "" || permissions.includes(area));
}

/** The package feature a customer's tool needs (the server refuses it without); tools not listed need none. */
export const toolFeatures: Record<string, string> = {
  calendar: "calendar", mailboxes: "email", webmail: "webmail", spam: "spam_filter",
  domains: "domains", addDomain: "domains", redirects: "redirects", phpExtensions: "php_extensions", dns: "dns_editor", ssl: "ssl",
  fileManager: "file_manager", webDisk: "webdisk", ftp: "ftp", backups: "backups", restoreFiles: "backups", redis: "redis",
  cron: "cron", sshKeys: "ssh", terminal: "ssh", devtools: "apps", git: "git", installer: "apps", wordpress: "apps", apps: "apps",
  bandwidth: "stats", visitors: "stats", logs: "logs", resourceUse: "stats", waf: "waf", malware: "malware_scanner",
};

/** Whether a customer whose package has these features can use a tool. */
export function featureHas(features: readonly string[], key: string): boolean {
  const f = toolFeatures[key];
  return f === undefined || features.includes(f);
}

/**
 * The tool sections of a role; a sub-user's only have what it was given, and a customer's
 * only what its package allows (features, when known).
 */
export function toolGroups(role: string | undefined, permissions?: readonly string[], staff = false, features?: readonly string[]): ToolGroup[] {
  const groups = role === "admin" ? admin : role === "reseller" ? reseller : user;
  if (!permissions && !features) return groups;
  const has = staff ? staffHas : subUserHas;
  return groups
    .map((g) => ({ ...g, tools: g.tools.filter((t) => (!permissions || has(permissions, t.to)) && (!features || groups !== user || featureHas(features, t.key))) }))
    .filter((g) => g.tools.length > 0);
}

/** One entry of the sidebar: a page, under one section only. */
export type PageLink = Pick<Tool, "to" | "icon" | "color"> & { label: string };

/**
 * The sidebar: every page once, in the section with most of its tools. A page's cards are tabs
 * on it, so they are not repeated here; the home page and the search still list each of them.
 */
export function pageGroups(role: string | undefined, permissions?: readonly string[], staff = false, features?: readonly string[]): (Omit<ToolGroup, "tools"> & { pages: PageLink[] })[] {
  const groups = toolGroups(role, permissions, staff, features);
  const count = (g: ToolGroup, to: string) => g.tools.filter((t) => t.to === to).length;
  const home = (to: string) => groups.reduce((best, g) => (count(g, to) > count(best, to) ? g : best));
  const every = toolGroups(role).flatMap((g) => g.tools);
  return groups
    .map(({ tools, ...g }) => ({
      ...g,
      pages: [...new Set(tools.map((t) => t.to))].filter((to) => to !== "/" && home(to).key === g.key).map((to) => {
        const same = every.filter((t) => t.to === to);
        const main = same.find((t) => t.page) ?? same.find((t) => !t.hash) ?? same[0]!;
        return { to, icon: main.icon, color: main.color, label: main.page ?? main.key };
      }),
    }))
    .filter((g) => g.pages.length > 0);
}

/** The entry a path belongs to: /dns/<zone> is under /dns. */
export function currentPage(pages: readonly string[], path: string): string | undefined {
  return pages.filter((p) => path === p || path.startsWith(`${p}/`)).sort((a, b) => b.length - a.length)[0];
}

/** Every tool of a role once (the first section that has it). */
export function allTools(role: string | undefined, permissions?: readonly string[], staff = false, features?: readonly string[]): (Tool & { group: string })[] {
  const seen = new Set<string>();
  const out: (Tool & { group: string })[] = [];
  for (const g of toolGroups(role, permissions, staff, features)) {
    for (const t of g.tools) {
      const id = `${g.key}:${t.key}`;
      if (!seen.has(id)) {
        seen.add(id);
        out.push({ ...t, group: g.key });
      }
    }
  }
  return out;
}

/** Whether a tool matches a search: its label, section or keywords. */
export function matches(t: Tool, label: string, group: string, q: string): boolean {
  if (!q) return true;
  const hay = `${label} ${group} ${t.keywords ?? ""}`.toLowerCase();
  return q.toLowerCase().split(/\s+/).filter(Boolean).every((w) => hay.includes(w));
}
