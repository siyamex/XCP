package httpapi

import (
	"context"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/siyamex/XCP/internal/accounts"
	"github.com/siyamex/XCP/internal/advisor"
	"github.com/siyamex/XCP/internal/agentrpc"
	"github.com/siyamex/XCP/internal/alerts"
	"github.com/siyamex/XCP/internal/announcements"
	"github.com/siyamex/XCP/internal/appinstall"
	"github.com/siyamex/XCP/internal/apptools"
	"github.com/siyamex/XCP/internal/audit"
	"github.com/siyamex/XCP/internal/auth"
	"github.com/siyamex/XCP/internal/backups"
	"github.com/siyamex/XCP/internal/billing"
	"github.com/siyamex/XCP/internal/branding"
	"github.com/siyamex/XCP/internal/calendar"
	"github.com/siyamex/XCP/internal/cronjobs"
	"github.com/siyamex/XCP/internal/databases"
	"github.com/siyamex/XCP/internal/dbservers"
	"github.com/siyamex/XCP/internal/dbupgrade"
	"github.com/siyamex/XCP/internal/dnsprovider"
	"github.com/siyamex/XCP/internal/domains"
	"github.com/siyamex/XCP/internal/files"
	"github.com/siyamex/XCP/internal/firewall"
	"github.com/siyamex/XCP/internal/ftp"
	"github.com/siyamex/XCP/internal/gitdeploy"
	"github.com/siyamex/XCP/internal/hooks"
	"github.com/siyamex/XCP/internal/ids"
	"github.com/siyamex/XCP/internal/importer"
	"github.com/siyamex/XCP/internal/ips"
	"github.com/siyamex/XCP/internal/jobs"
	"github.com/siyamex/XCP/internal/languages"
	"github.com/siyamex/XCP/internal/lists"
	"github.com/siyamex/XCP/internal/mail"
	"github.com/siyamex/XCP/internal/malware"
	"github.com/siyamex/XCP/internal/messages"
	"github.com/siyamex/XCP/internal/mofh"
	"github.com/siyamex/XCP/internal/nodes"
	"github.com/siyamex/XCP/internal/offered"
	"github.com/siyamex/XCP/internal/phpversions"
	"github.com/siyamex/XCP/internal/plans"
	"github.com/siyamex/XCP/internal/plugins"
	"github.com/siyamex/XCP/internal/prefs"
	"github.com/siyamex/XCP/internal/rediscache"
	"github.com/siyamex/XCP/internal/resellers"
	"github.com/siyamex/XCP/internal/resources"
	"github.com/siyamex/XCP/internal/samlsso"
	"github.com/siyamex/XCP/internal/search"
	"github.com/siyamex/XCP/internal/serverinfo"
	"github.com/siyamex/XCP/internal/serversettings"
	"github.com/siyamex/XCP/internal/site"
	"github.com/siyamex/XCP/internal/skeletons"
	"github.com/siyamex/XCP/internal/sshkeys"
	"github.com/siyamex/XCP/internal/ssl"
	"github.com/siyamex/XCP/internal/sso"
	"github.com/siyamex/XCP/internal/staff"
	"github.com/siyamex/XCP/internal/stats"
	"github.com/siyamex/XCP/internal/store"
	"github.com/siyamex/XCP/internal/support"
	"github.com/siyamex/XCP/internal/team"
	"github.com/siyamex/XCP/internal/terminal"
	"github.com/siyamex/XCP/internal/tickets"
	"github.com/siyamex/XCP/internal/transfer"
	"github.com/siyamex/XCP/internal/uptime"
	"github.com/siyamex/XCP/internal/waf"
	"github.com/siyamex/XCP/internal/webapps"
	"github.com/siyamex/XCP/internal/webdisk"
	"github.com/siyamex/XCP/internal/webhooks"
	"github.com/siyamex/XCP/internal/wpmanager"
	"github.com/siyamex/XCP/internal/zones"
)

// Deps are the services the HTTP layer needs.
type Deps struct {
	Auth          *auth.Service
	Plans         *plans.Service
	Accounts      *accounts.Service
	Domains       *domains.Service
	Databases     *databases.Service
	Mail          *mail.Service
	Files         *files.Service
	FTP           *ftp.Service
	Cron          *cronjobs.Service
	Tools         *apptools.Service
	Git           *gitdeploy.Service
	Apps          *webapps.Service
	Installer     *appinstall.Service
	WordPress     *wpmanager.Service
	Importer      *importer.Service
	Transfers     *transfer.Service
	WAF           *waf.Service
	Redis         *rediscache.Service
	Malware       *malware.Service
	Advisor       *advisor.Service
	Staff         *staff.Service
	Support       *support.Service
	Uptime        *uptime.Service
	Mofh          *mofh.Service
	Billing       *billing.Service
	Offered       *offered.Service
	Webhooks      *webhooks.Service
	Tickets       *tickets.Service
	DNSProviders  *dnsprovider.Service
	DBUpgrade     *dbupgrade.Service
	PHP           *phpversions.Service
	Plugins       *plugins.Service
	Lists         *lists.Service
	DBServers     *dbservers.Service
	Nodes         *nodes.Service
	SSO           *sso.Service
	SAML          *samlsso.Service
	WebDisk       *webdisk.Service
	Calendar      *calendar.Service
	Resources     *resources.Service
	Team          *team.Service
	Search        *search.Service
	Prefs         *prefs.Service
	SSH           *sshkeys.Service
	Terminal      *terminal.Service
	IPs           *ips.Service
	Alerts        *alerts.Service
	Announcements *announcements.Service
	Languages     *languages.Service
	Hooks         *hooks.Service
	Branding      *branding.Service
	Site          *site.Service
	Skeletons     *skeletons.Service
	Audit         *audit.Recorder
	Stats         *stats.Service
	Backups       *backups.Service
	ServerInfo    *serverinfo.Service
	Settings      *serversettings.Service
	Resellers     *resellers.Service
	Messages      *messages.Service
	Firewall      *firewall.Service
	Zones         *zones.Service
	SSL           *ssl.Service
	Jobs          *jobs.Queue
	Agent         agentrpc.Client
	Log           *slog.Logger
	// SecureCookies is false only in local development over plain HTTP
	// (api.insecure_dev_http); it also controls HSTS.
	SecureCookies bool
	// UI holds the built web app (index.html, assets/). Nil serves a "not built" message.
	UI fs.FS
}

// access is what a route requires from the caller.
type access int

const (
	public     access = iota // no session
	pendingMFA               // a session, even if the second factor is not done yet
	authed                   // a fully authenticated session
)

type handlerFunc func(w http.ResponseWriter, r *http.Request) error

type route struct {
	method, path string
	access       access
	// allowMustChange lets a login with a forced password change use the route.
	allowMustChange bool
	// roles limits an authenticated route to these login roles (empty: any role).
	roles []string
	// crossSite lets a public POST come from another site: the identity provider posts its answer to the panel from its own page (SAML). That answer
	// is checked by its signature and the request id in a cookie, not by where it came from.
	crossSite bool
	h         handlerFunc
}

// adminOnly limits a route to admins (resellers join for their own packages in P2).
var adminOnly = []string{store.RoleAdmin}

// adminOrReseller is for managing customers' accounts and the packages for them.
var adminOrReseller = []string{store.RoleAdmin, store.RoleReseller}

// resellerOnly is for a reseller's own pages.
var resellerOnly = []string{store.RoleReseller}

// adminOrUser is for an account's own features: the service lets a user
// reach only their own account.
var adminOrUser = []string{store.RoleAdmin, store.RoleUser}

// anyAccountRole is for what an account's owner, its reseller and the admins may all see.
var anyAccountRole = []string{store.RoleAdmin, store.RoleReseller, store.RoleUser}

// resellerOrUser: a reseller or a customer, not an admin.
var resellerOrUser = []string{store.RoleReseller, store.RoleUser}

// Server is the xcp-api HTTP handler.
type Server struct {
	Deps
	mux        *http.ServeMux
	routes     []route
	cookieName string
	loginRate  *rateLimiter // ADR-0221
	publicRate *rateLimiter
	uiGzip     sync.Map // spa.go
}

// New builds the handler with all routes.
func New(d Deps) *Server {
	s := &Server{
		Deps: d, mux: http.NewServeMux(), cookieName: "xcp_session",
		loginRate: newRateLimiter(loginLimit.burst, loginLimit.rate), publicRate: newRateLimiter(publicLimit.burst, publicLimit.rate),
	}
	if d.SecureCookies {
		// __Host- cookies must be Secure, path /, and have no Domain: they
		// cannot be set or overwritten by a sibling subdomain.
		s.cookieName = "__Host-xcp_session"
	}
	s.routes = []route{
		{method: "GET", path: "/api/v1/health", access: public, h: s.health},
		{method: "POST", path: "/api/v1/auth/login", access: public, h: s.login},
		{method: "POST", path: "/api/v1/auth/password-reset", access: public, h: s.requestReset},
		{method: "POST", path: "/api/v1/auth/password-reset/confirm", access: public, h: s.confirmReset},
		{method: "POST", path: "/api/v1/auth/email/confirm", access: public, h: s.confirmEmail},
		{method: "POST", path: "/api/v1/auth/support", access: public, h: s.redeemSupportLink},
		{method: "GET", path: "/api/v1/auth/oidc", access: public, h: s.ssoPublic},
		{method: "GET", path: "/api/v1/auth/oidc/start", access: public, h: s.ssoStart},
		{method: "GET", path: "/api/v1/auth/oidc/callback", access: public, h: s.ssoCallback},
		{method: "GET", path: "/api/v1/auth/saml", access: public, h: s.samlPublic},
		{method: "GET", path: "/api/v1/auth/saml/start", access: public, h: s.samlStart},
		{method: "POST", path: "/api/v1/auth/saml/acs", access: public, crossSite: true, h: s.samlACS},
		{method: "GET", path: "/api/v1/auth/saml/metadata", access: public, h: s.samlMetadata},
		{method: "GET", path: "/api/v1/server/saml", access: authed, roles: adminOnly, h: s.getSAML},
		{method: "PUT", path: "/api/v1/server/saml", access: authed, roles: adminOnly, h: s.putSAML},
		{method: "POST", path: "/api/v1/server/saml/test", access: authed, roles: adminOnly, h: s.testSAML},
		{method: "GET", path: "/api/v1/server/sso", access: authed, roles: adminOnly, h: s.getSSO},
		{method: "PUT", path: "/api/v1/server/sso", access: authed, roles: adminOnly, h: s.putSSO},
		{method: "POST", path: "/api/v1/server/sso/test", access: authed, roles: adminOnly, h: s.testSSO},
		{method: "GET", path: "/api/v1/store/plans", access: public, h: s.storePlans},
		{method: "POST", path: "/api/v1/store/orders", access: public, h: s.storeOrder},
		{method: "GET", path: "/api/v1/store/orders/{id}", access: public, h: s.storeOrderStatus},
		{method: "POST", path: "/api/v1/store/renew", access: public, h: s.storeRenew},
		{method: "GET", path: "/api/v1/store/domains/search", access: public, h: s.searchDomain},
		{method: "POST", path: "/api/v1/store/domain-orders", access: public, h: s.orderDomain},
		{method: "GET", path: "/api/v1/store/subdomains", access: public, h: s.searchSubdomain},
		{method: "GET", path: "/api/v1/offered-domains", access: authed, h: s.listOfferedDomains},
		{method: "GET", path: "/api/v1/server/offered-domains", access: authed, roles: adminOnly, h: s.getOfferedDomains},
		{method: "PUT", path: "/api/v1/server/offered-domains", access: authed, roles: adminOnly, h: s.putOfferedDomains},
		{method: "GET", path: "/api/v1/billing/domain-prices", access: authed, roles: adminOnly, h: s.listDomainPrices},
		{method: "GET", path: "/api/v1/billing/report", access: authed, roles: adminOnly, h: s.billingReport},
		{method: "GET", path: "/api/v1/billing/insights", access: authed, roles: adminOnly, h: s.billingInsights},
		{method: "GET", path: "/api/v1/billing/report.pdf", access: authed, roles: adminOnly, h: s.billingReportPDF},
		{method: "GET", path: "/api/v1/billing/invoices.csv", access: authed, roles: adminOnly, h: s.billingInvoicesCSV},
		{method: "GET", path: "/api/v1/billing/coupons", access: authed, roles: adminOnly, h: s.listCoupons},
		{method: "PUT", path: "/api/v1/billing/coupons/{code}", access: authed, roles: adminOnly, h: s.putCoupon},
		{method: "DELETE", path: "/api/v1/billing/coupons/{code}", access: authed, roles: adminOnly, h: s.deleteCoupon},
		{method: "POST", path: "/api/v1/billing/invoices", access: authed, roles: adminOnly, h: s.createInvoice},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/items", access: authed, roles: adminOrReseller, h: s.listBillableItems},
		{method: "POST", path: "/api/v1/billing/accounts/{id}/items", access: authed, roles: adminOrReseller, h: s.addBillableItem},
		{method: "POST", path: "/api/v1/billing/accounts/{id}/items/invoice", access: authed, roles: adminOrReseller, h: s.invoiceBillableItems},
		{method: "DELETE", path: "/api/v1/billing/items/{id}", access: authed, roles: adminOrReseller, h: s.deleteBillableItem},
		{method: "GET", path: "/api/v1/billing/quotes", access: authed, roles: adminOnly, h: s.listQuotes},
		{method: "GET", path: "/api/v1/billing/bundles", access: authed, roles: adminOnly, h: s.listBundles},
		{method: "POST", path: "/api/v1/billing/bundles", access: authed, roles: adminOnly, h: s.saveBundle},
		{method: "PUT", path: "/api/v1/billing/bundles/{id}", access: authed, roles: adminOnly, h: s.saveBundle},
		{method: "DELETE", path: "/api/v1/billing/bundles/{id}", access: authed, roles: adminOnly, h: s.deleteBundle},
		{method: "POST", path: "/api/v1/billing/quotes", access: authed, roles: adminOnly, h: s.offerQuote},
		{method: "DELETE", path: "/api/v1/billing/quotes/{id}", access: authed, roles: adminOnly, h: s.withdrawQuote},
		{method: "GET", path: "/api/v1/me/billing/quotes", access: authed, roles: []string{store.RoleUser}, h: s.myQuotes},
		{method: "POST", path: "/api/v1/me/billing/quotes/{id}/accept", access: authed, roles: []string{store.RoleUser}, h: s.decideQuote(true)},
		{method: "POST", path: "/api/v1/me/billing/quotes/{id}/decline", access: authed, roles: []string{store.RoleUser}, h: s.decideQuote(false)},
		{method: "GET", path: "/api/v1/billing/addons", access: authed, roles: adminOnly, h: s.listAddons},
		{method: "POST", path: "/api/v1/billing/addons", access: authed, roles: adminOnly, h: s.saveAddon},
		{method: "PUT", path: "/api/v1/billing/addons/{id}", access: authed, roles: adminOnly, h: s.saveAddon},
		{method: "DELETE", path: "/api/v1/billing/addons/{id}", access: authed, roles: adminOnly, h: s.deleteAddon},
		{method: "GET", path: "/api/v1/billing/deliveries", access: authed, roles: adminOnly, h: s.listDeliveries},
		{method: "GET", path: "/api/v1/billing/customer-groups", access: authed, roles: adminOrReseller, h: s.listCustomerGroups},
		{method: "POST", path: "/api/v1/billing/customer-groups", access: authed, roles: adminOrReseller, h: s.saveCustomerGroup},
		{method: "PUT", path: "/api/v1/billing/customer-groups/{id}", access: authed, roles: adminOrReseller, h: s.saveCustomerGroup},
		{method: "DELETE", path: "/api/v1/billing/customer-groups/{id}", access: authed, roles: adminOrReseller, h: s.deleteCustomerGroup},
		{method: "GET", path: "/api/v1/billing/customers/{id}/meta", access: authed, roles: adminOrReseller, h: s.getCustomerMeta},
		{method: "PUT", path: "/api/v1/billing/customers/{id}/meta", access: authed, roles: adminOrReseller, h: s.putCustomerMeta},
		{method: "GET", path: "/api/v1/billing/duplicates", access: authed, roles: adminOrReseller, h: s.listDuplicates},
		{method: "GET", path: "/api/v1/me/billing/addresses", access: authed, roles: []string{store.RoleUser}, h: s.getMyAddresses},
		{method: "GET", path: "/api/v1/billing/downloads", access: authed, roles: adminOrReseller, h: s.listDownloads},
		{method: "POST", path: "/api/v1/billing/downloads", access: authed, roles: adminOrReseller, h: s.addDownload},
		{method: "DELETE", path: "/api/v1/billing/downloads/{id}", access: authed, roles: adminOrReseller, h: s.deleteDownload},
		{method: "GET", path: "/api/v1/me/billing/downloads", access: authed, roles: []string{store.RoleUser}, h: s.myDownloads},
		{method: "GET", path: "/api/v1/me/billing/downloads/{id}", access: authed, roles: []string{store.RoleUser}, h: s.myDownload},
		{method: "PUT", path: "/api/v1/me/billing/addresses", access: authed, roles: []string{store.RoleUser}, h: s.putMyAddresses},
		{method: "POST", path: "/api/v1/billing/deliveries/{id}", access: authed, roles: adminOnly, h: s.deliver},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/addons", access: authed, roles: adminOnly, h: s.accountAddons},
		{method: "POST", path: "/api/v1/store/quote", access: public, h: s.storeQuote},
		{method: "POST", path: "/api/v1/me/billing/upgrade", access: authed, roles: []string{store.RoleUser}, h: s.upgradeMine},
		{method: "POST", path: "/api/v1/me/billing/downgrade", access: authed, roles: []string{store.RoleUser}, h: s.downgradeMine},
		{method: "GET", path: "/api/v1/me/billing/addons", access: authed, roles: []string{store.RoleUser}, h: s.myAddons},
		{method: "POST", path: "/api/v1/me/billing/addons", access: authed, roles: []string{store.RoleUser}, h: s.buyAddon},
		{method: "POST", path: "/api/v1/me/billing/addons/{id}/cancel", access: authed, roles: []string{store.RoleUser}, h: s.cancelMyAddon},
		{method: "PUT", path: "/api/v1/billing/domain-prices/{tld}", access: authed, roles: adminOnly, h: s.putDomainPrice},
		{method: "DELETE", path: "/api/v1/billing/domain-prices/{tld}", access: authed, roles: adminOnly, h: s.deleteDomainPrice},
		{method: "POST", path: "/api/v1/billing/orders/{id}/registered", access: authed, roles: adminOnly, h: s.markDomainRegistered},
		{method: "GET", path: "/api/v1/billing/domain-registrations", access: authed, roles: adminOnly, h: s.listDomainRegistrations},
		{method: "GET", path: "/api/v1/billing/domain-registrations/{domain}/nameservers", access: authed, roles: adminOnly, h: s.getDomainNameservers},
		{method: "PUT", path: "/api/v1/billing/domain-registrations/{domain}/nameservers", access: authed, roles: adminOnly, h: s.putDomainNameservers},
		{method: "GET", path: "/api/v1/billing/orders/{id}/transfer-code", access: authed, roles: adminOnly, h: s.getTransferCode},
		{method: "GET", path: "/api/v1/me/billing/domains", access: authed, roles: []string{store.RoleUser}, h: s.listMyDomains},
		{method: "PUT", path: "/api/v1/billing/domain-registrations/{domain}/protection", access: authed, roles: adminOnly, h: s.putDomainProtection},
		{method: "POST", path: "/api/v1/billing/domain-registrations/{domain}/auth-code", access: authed, roles: adminOnly, h: s.domainAuthCode},
		{method: "PUT", path: "/api/v1/billing/domain-registrations/{domain}/contact", access: authed, roles: adminOnly, h: s.putDomainContact},
		{method: "PUT", path: "/api/v1/me/billing/domains/{domain}/protection", access: authed, roles: []string{store.RoleUser}, h: s.putDomainProtection},
		{method: "POST", path: "/api/v1/me/billing/domains/{domain}/auth-code", access: authed, roles: []string{store.RoleUser}, h: s.domainAuthCode},
		{method: "PUT", path: "/api/v1/me/billing/domains/{domain}/contact", access: authed, roles: []string{store.RoleUser}, h: s.putDomainContact},
		{method: "GET", path: "/api/v1/me/billing/domains/{domain}/nameservers", access: authed, roles: []string{store.RoleUser}, h: s.getDomainNameservers},
		{method: "PUT", path: "/api/v1/me/billing/domains/{domain}/nameservers", access: authed, roles: []string{store.RoleUser}, h: s.putDomainNameservers},
		{method: "GET", path: "/api/v1/billing/affiliates", access: authed, roles: adminOnly, h: s.listAffiliates},
		{method: "POST", path: "/api/v1/billing/affiliates/{id}/payout", access: authed, roles: adminOnly, h: s.payOutAffiliate},
		{method: "GET", path: "/api/v1/me/billing/affiliate", access: authed, roles: []string{store.RoleUser}, h: s.getMyAffiliate},
		{method: "POST", path: "/api/v1/me/billing/affiliate", access: authed, roles: []string{store.RoleUser}, h: s.joinAffiliates},
		{method: "GET", path: "/api/v1/store/orders/{id}/receipt", access: public, h: s.storeReceipt},
		{method: "GET", path: "/api/v1/store/orders/{id}/invoice", access: public, h: s.storeInvoice},
		{method: "GET", path: "/api/v1/store/orders/{id}/invoice.pdf", access: public, h: s.storeInvoicePDF},
		{method: "GET", path: "/api/v1/store/orders/{id}/credit-notes/{number}", access: public, h: s.storeCreditNotePDF},
		{method: "POST", path: "/api/v1/store/orders/{id}/pay", access: public, h: s.storePay},
		{method: "POST", path: "/api/v1/store/orders/{id}/paypal-capture", access: public, h: s.storePayPalCapture},
		{method: "POST", path: "/api/v1/store/orders/{id}/check-payment", access: public, h: s.storeCheckPayment},
		{method: "POST", path: "/api/v1/billing/orders/{id}/cancel", access: authed, roles: adminOrReseller, h: s.cancelInvoice},
		{method: "POST", path: "/api/v1/billing/orders/{id}/edit", access: authed, roles: adminOrReseller, h: s.editInvoice},
		{method: "POST", path: "/api/v1/billing/orders/bulk", access: authed, roles: adminOrReseller, h: s.billingBulk},
		{method: "GET", path: "/api/v1/billing/reconcile", access: authed, roles: adminOrReseller, h: s.billingReconcile},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/credit", access: authed, roles: adminOnly, h: s.getAccountCredit},
		{method: "POST", path: "/api/v1/billing/accounts/{id}/credit", access: authed, roles: adminOnly, h: s.addAccountCredit},
		{method: "POST", path: "/api/v1/me/billing/invoices/{id}/credit", access: authed, roles: []string{store.RoleUser}, h: s.useMyCredit},
		{method: "POST", path: "/api/v1/store/stripe-webhook", access: public, h: s.storeWebhook},
		{method: "POST", path: "/api/v1/store/gateways/{gateway}/callback", access: public, h: s.storeGatewayCallback},
		{method: "GET", path: "/api/v1/archives/{address}", access: public, h: s.publicArchive},
		{method: "GET", path: "/api/v1/archives/{address}/{key}", access: public, h: s.publicArchivePost},
		{method: "GET", path: "/api/v1/me/billing", access: authed, roles: []string{store.RoleUser}, h: s.myBilling},
		{method: "POST", path: "/api/v1/me/billing/renew", access: authed, roles: []string{store.RoleUser}, h: s.myRenew},
		{method: "GET", path: "/api/v1/me/billing/profile", access: authed, roles: []string{store.RoleUser}, h: s.getMyBillingProfile},
		{method: "PUT", path: "/api/v1/me/billing/profile", access: authed, roles: []string{store.RoleUser}, h: s.putMyBillingProfile},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/profile", access: authed, roles: adminOnly, h: s.getAccountBillingProfile},
		{method: "PUT", path: "/api/v1/billing/accounts/{id}/profile", access: authed, roles: adminOnly, h: s.putAccountBillingProfile},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/export", access: authed, roles: adminOnly, h: s.exportAccountCustomer},
		{method: "GET", path: "/api/v1/billing/accounts/{id}/timeline", access: authed, roles: adminOnly, h: s.accountTimeline},
		{method: "POST", path: "/api/v1/billing/privacy/erase", access: authed, roles: adminOnly, h: s.eraseCustomer},
		{method: "GET", path: "/api/v1/me/billing/card", access: authed, roles: []string{store.RoleUser}, h: s.getMyCard},
		{method: "DELETE", path: "/api/v1/me/billing/card", access: authed, roles: []string{store.RoleUser}, h: s.removeMyCard},
		{method: "GET", path: "/api/v1/me/billing/export", access: authed, roles: []string{store.RoleUser}, h: s.exportMyData},
		{method: "PUT", path: "/api/v1/me/billing/plan", access: authed, roles: []string{store.RoleUser}, h: s.setMyPlan},
		{method: "POST", path: "/api/v1/me/billing/cancel", access: authed, roles: []string{store.RoleUser}, h: s.cancelMine},
		{method: "POST", path: "/api/v1/me/billing/resume", access: authed, roles: []string{store.RoleUser}, h: s.resumeMine},
		{method: "POST", path: "/api/v1/server/nodes/sync-config", access: authed, roles: adminOnly, h: s.syncNodeConfig},
		{method: "GET", path: "/api/v1/billing/summary", access: authed, roles: adminOrReseller, h: s.billingSummary},
		{method: "GET", path: "/api/v1/billing/settings", access: authed, roles: adminOrReseller, h: s.getBillingSettings},
		{method: "PUT", path: "/api/v1/billing/settings", access: authed, roles: adminOrReseller, h: s.putBillingSettings},
		{method: "GET", path: "/api/v1/billing/prices", access: authed, roles: adminOrReseller, h: s.listBillingPrices},
		{method: "PUT", path: "/api/v1/billing/prices/{id}", access: authed, roles: adminOrReseller, h: s.putBillingPrice},
		{method: "GET", path: "/api/v1/billing/subscriptions", access: authed, roles: adminOrReseller, h: s.listSubscriptions},
		{method: "PUT", path: "/api/v1/billing/subscriptions/{id}", access: authed, roles: adminOrReseller, h: s.putSubscription},
		{method: "DELETE", path: "/api/v1/billing/subscriptions/{id}", access: authed, roles: adminOrReseller, h: s.deleteSubscription},
		{method: "GET", path: "/api/v1/billing/orders", access: authed, roles: adminOrReseller, h: s.listBillingOrders},
		{method: "GET", path: "/api/v1/billing/emails", access: authed, roles: adminOrReseller, h: s.listBillingEmails},
		{method: "POST", path: "/api/v1/billing/emails/{id}/resend", access: authed, roles: adminOrReseller, h: s.resendBillingEmail},
		{method: "GET", path: "/api/v1/billing/gateway-log", access: authed, roles: adminOrReseller, h: s.listGatewayLog},
		{method: "GET", path: "/api/v1/me/billing/mail-prefs", access: authed, roles: []string{store.RoleUser}, h: s.getMyMailPrefs},
		{method: "PUT", path: "/api/v1/me/billing/mail-prefs", access: authed, roles: []string{store.RoleUser}, h: s.putMyMailPrefs},
		{method: "POST", path: "/api/v1/billing/orders/{id}/paid", access: authed, roles: adminOrReseller, h: s.markOrderPaid},
		{method: "POST", path: "/api/v1/billing/orders/{id}/retry", access: authed, roles: adminOrReseller, h: s.retryOrder},
		{method: "POST", path: "/api/v1/billing/orders/{id}/dispute-cleared", access: authed, roles: adminOrReseller, h: s.clearDispute},
		{method: "POST", path: "/api/v1/billing/orders/{id}/refund", access: authed, roles: adminOrReseller, h: s.refundOrder},
		{method: "GET", path: "/api/v1/mofh", access: authed, roles: adminOnly, h: s.getMofh},
		{method: "PUT", path: "/api/v1/mofh", access: authed, roles: adminOnly, h: s.putMofh},
		{method: "DELETE", path: "/api/v1/mofh", access: authed, roles: adminOnly, h: s.deleteMofh},
		{method: "POST", path: "/api/v1/mofh/test", access: authed, roles: adminOnly, h: s.testMofh},
		{method: "GET", path: "/api/v1/mofh/packages", access: authed, roles: adminOnly, h: s.mofhPackages},
		{method: "POST", path: "/api/v1/mofh/domain-check", access: authed, roles: adminOnly, h: s.mofhDomainCheck},
		{method: "GET", path: "/api/v1/mofh/accounts", access: authed, roles: adminOnly, h: s.listMofhAccounts},
		{method: "POST", path: "/api/v1/mofh/accounts", access: authed, roles: adminOnly, h: s.createMofhAccount},
		{method: "POST", path: "/api/v1/mofh/accounts/{id}/suspend", access: authed, roles: adminOnly, h: s.suspendMofhAccount},
		{method: "POST", path: "/api/v1/mofh/accounts/{id}/unsuspend", access: authed, roles: adminOnly, h: s.unsuspendMofhAccount},
		{method: "DELETE", path: "/api/v1/mofh/accounts/{id}", access: authed, roles: adminOnly, h: s.removeMofhAccount},
		{method: "PUT", path: "/api/v1/mofh/accounts/{id}/password", access: authed, roles: adminOnly, h: s.mofhAccountPassword},
		{method: "PUT", path: "/api/v1/mofh/accounts/{id}/plan", access: authed, roles: adminOnly, h: s.mofhAccountPlan},
		{method: "GET", path: "/api/v1/webhooks", access: authed, roles: adminOrReseller, h: s.listWebhooks},
		{method: "POST", path: "/api/v1/webhooks", access: authed, roles: adminOrReseller, h: s.createWebhook},
		{method: "PUT", path: "/api/v1/webhooks/{id}", access: authed, roles: adminOrReseller, h: s.updateWebhook},
		{method: "DELETE", path: "/api/v1/webhooks/{id}", access: authed, roles: adminOrReseller, h: s.deleteWebhook},
		{method: "POST", path: "/api/v1/webhooks/{id}/test", access: authed, roles: adminOrReseller, h: s.testWebhook},
		{method: "GET", path: "/api/v1/webhooks/{id}/deliveries", access: authed, roles: adminOrReseller, h: s.webhookDeliveries},
		{method: "GET", path: "/api/v1/tickets", access: authed, roles: anyAccountRole, h: s.listTickets},
		{method: "POST", path: "/api/v1/tickets", access: authed, roles: anyAccountRole, h: s.createTicket},
		{method: "GET", path: "/api/v1/tickets/{id}", access: authed, roles: anyAccountRole, h: s.getTicket},
		{method: "POST", path: "/api/v1/tickets/{id}/messages", access: authed, roles: anyAccountRole, h: s.replyTicket},
		{method: "POST", path: "/api/v1/tickets/{id}/close", access: authed, roles: anyAccountRole, h: s.closeTicket},
		{method: "POST", path: "/api/v1/tickets/{id}/escalate", access: authed, roles: anyAccountRole, h: s.escalateTicket},
		{method: "POST", path: "/api/v1/tickets/{id}/merge", access: authed, roles: adminOrReseller, h: s.mergeTicket},
		{method: "POST", path: "/api/v1/tickets/{id}/rating", access: authed, roles: []string{store.RoleUser, store.RoleReseller}, h: s.rateTicket},
		{method: "PATCH", path: "/api/v1/tickets/{id}", access: authed, roles: anyAccountRole, h: s.updateTicket},
		{method: "GET", path: "/api/v1/tickets/{id}/attachments/{file}", access: authed, roles: anyAccountRole, h: s.ticketFile},
		{method: "GET", path: "/api/v1/tickets/options", access: authed, roles: anyAccountRole, h: s.ticketOptions},
		{method: "GET", path: "/api/v1/kb", access: authed, roles: anyAccountRole, h: s.listArticles},
		{method: "POST", path: "/api/v1/kb", access: authed, roles: adminOrReseller, h: s.createArticle},
		{method: "GET", path: "/api/v1/kb/{id}", access: authed, roles: anyAccountRole, h: s.getArticle},
		{method: "PUT", path: "/api/v1/kb/{id}", access: authed, roles: adminOrReseller, h: s.updateArticle},
		{method: "DELETE", path: "/api/v1/kb/{id}", access: authed, roles: adminOrReseller, h: s.deleteArticle},
		{method: "GET", path: "/api/v1/store/kb", access: public, h: s.publicArticles},
		{method: "GET", path: "/api/v1/store/kb/{id}", access: public, h: s.publicArticle},
		{method: "PUT", path: "/api/v1/tickets/desk", access: authed, roles: adminOrReseller, h: s.putTicketDesk},
		{method: "GET", path: "/api/v1/tickets/report", access: authed, roles: adminOrReseller, h: s.ticketReport},
		{method: "POST", path: "/api/v1/tickets/inbound-secret", access: authed, roles: adminOnly, h: s.newTicketInboundSecret},
		{method: "POST", path: "/api/v1/tickets/inbound", access: public, h: s.ticketInbound},
		{method: "GET", path: "/api/v1/server/dns-providers", access: authed, roles: adminOnly, h: s.listDNSProviders},
		{method: "POST", path: "/api/v1/server/dns-providers", access: authed, roles: adminOnly, h: s.createDNSProvider},
		{method: "PUT", path: "/api/v1/server/dns-providers/{id}", access: authed, roles: adminOnly, h: s.updateDNSProvider},
		{method: "DELETE", path: "/api/v1/server/dns-providers/{id}", access: authed, roles: adminOnly, h: s.deleteDNSProvider},
		{method: "POST", path: "/api/v1/server/dns-providers/{id}/test", access: authed, roles: adminOnly, h: s.testDNSProvider},
		{method: "GET", path: "/api/v1/server/dns-zone-provider/{id}", access: authed, roles: adminOnly, h: s.getZoneProvider},
		{method: "PUT", path: "/api/v1/server/dns-zone-provider/{id}", access: authed, roles: adminOnly, h: s.putZoneProvider},
		{method: "DELETE", path: "/api/v1/server/dns-zone-provider/{id}", access: authed, roles: adminOnly, h: s.deleteZoneProvider},
		{method: "POST", path: "/api/v1/server/dns-zone-provider/{id}/sync", access: authed, roles: adminOnly, h: s.syncZoneProvider},
		{method: "GET", path: "/api/v1/server/dns-cluster", access: authed, roles: adminOnly, h: s.getDNSCluster},
		{method: "POST", path: "/api/v1/server/dns-cluster", access: authed, roles: adminOnly, h: s.addDNSSecondary},
		{method: "PUT", path: "/api/v1/server/dns-cluster/{id}", access: authed, roles: adminOnly, h: s.updateDNSSecondary},
		{method: "DELETE", path: "/api/v1/server/dns-cluster/{id}", access: authed, roles: adminOnly, h: s.deleteDNSSecondary},
		{method: "GET", path: "/api/v1/server/dns-cluster/{id}/status", access: authed, roles: adminOnly, h: s.dnsSecondaryStatus},
		{method: "GET", path: "/api/v1/accounts/{id}/webdisk", access: authed, roles: adminOrUser, h: s.listWebdisk},
		{method: "POST", path: "/api/v1/accounts/{id}/webdisk", access: authed, roles: adminOrUser, h: s.createWebdisk},
		{method: "PUT", path: "/api/v1/accounts/{id}/webdisk/{uid}", access: authed, roles: adminOrUser, h: s.updateWebdisk},
		{method: "DELETE", path: "/api/v1/accounts/{id}/webdisk/{uid}", access: authed, roles: adminOrUser, h: s.deleteWebdisk},
		{method: "GET", path: "/api/v1/accounts/{id}/calendar", access: authed, roles: adminOrUser, h: s.calendarOverview},
		{method: "GET", path: "/api/v1/support-links", access: authed, roles: adminOnly, h: s.listSupportLinks},
		{method: "POST", path: "/api/v1/support-links", access: authed, roles: adminOnly, h: s.createSupportLink},
		{method: "DELETE", path: "/api/v1/support-links/{id}", access: authed, roles: adminOnly, h: s.revokeSupportLink},
		{method: "POST", path: "/api/v1/auth/2fa/verify", access: pendingMFA, h: s.verify2FA},
		{method: "POST", path: "/api/v1/auth/2fa/passkey/begin", access: pendingMFA, h: s.beginPasskeyMFA},
		{method: "POST", path: "/api/v1/auth/2fa/passkey/finish", access: pendingMFA, h: s.finishPasskeyMFA},
		{method: "POST", path: "/api/v1/auth/passkey/begin", access: public, h: s.beginPasskeyLogin},
		{method: "POST", path: "/api/v1/auth/passkey/finish", access: public, h: s.finishPasskeyLogin},
		{method: "POST", path: "/api/v1/auth/logout", access: pendingMFA, h: s.logout},
		{method: "GET", path: "/api/v1/me", access: authed, allowMustChange: true, h: s.me},
		{method: "POST", path: "/api/v1/me/password", access: authed, allowMustChange: true, h: s.changePassword},
		{method: "POST", path: "/api/v1/me/reauth", access: authed, allowMustChange: true, h: s.reauth},
		{method: "GET", path: "/api/v1/me/email", access: authed, h: s.myEmail},
		{method: "GET", path: "/api/v1/me/accounts", access: authed, h: s.myAccounts},
		{method: "POST", path: "/api/v1/me/accounts", access: authed, h: s.linkAccount},
		{method: "POST", path: "/api/v1/me/accounts/{id}/switch", access: authed, h: s.switchAccount},
		{method: "DELETE", path: "/api/v1/me/accounts/{id}", access: authed, h: s.unlinkAccount},
		{method: "PUT", path: "/api/v1/me/email", access: authed, h: s.changeEmail},
		{method: "POST", path: "/api/v1/me/email/check", access: authed, h: s.checkEmail},
		{method: "GET", path: "/api/v1/me/preferences", access: authed, allowMustChange: true, h: s.getPrefs},
		{method: "PUT", path: "/api/v1/me/preferences", access: authed, allowMustChange: true, h: s.putPrefs},
		{method: "GET", path: "/api/v1/search", access: authed, h: s.search},
		{method: "GET", path: "/api/v1/me/tokens", access: authed, h: s.listTokens},
		{method: "POST", path: "/api/v1/me/tokens", access: authed, h: s.createToken},
		{method: "DELETE", path: "/api/v1/me/tokens/{id}", access: authed, h: s.revokeToken},
		{method: "GET", path: "/api/v1/me/sessions", access: authed, h: s.listSessions},
		{method: "DELETE", path: "/api/v1/me/sessions/{id}", access: authed, h: s.revokeSession},
		{method: "POST", path: "/api/v1/me/2fa/setup", access: authed, allowMustChange: true, h: s.setup2FA},
		{method: "POST", path: "/api/v1/me/2fa/confirm", access: authed, allowMustChange: true, h: s.confirm2FA},
		{method: "POST", path: "/api/v1/me/2fa/disable", access: authed, h: s.disable2FA},
		{method: "GET", path: "/api/v1/me/passkeys", access: authed, allowMustChange: true, h: s.listPasskeys},
		{method: "POST", path: "/api/v1/me/passkeys/begin", access: authed, allowMustChange: true, h: s.beginPasskeyRegistration},
		{method: "POST", path: "/api/v1/me/passkeys/finish", access: authed, allowMustChange: true, h: s.finishPasskeyRegistration},
		{method: "DELETE", path: "/api/v1/me/passkeys/{id}", access: authed, h: s.deletePasskey},

		{method: "GET", path: "/api/v1/features", access: authed, roles: adminOnly, h: s.listFeatures},
		{method: "GET", path: "/api/v1/feature-lists", access: authed, roles: adminOrReseller, h: s.listFeatureLists},
		{method: "POST", path: "/api/v1/feature-lists", access: authed, roles: adminOrReseller, h: s.createFeatureList},
		{method: "GET", path: "/api/v1/feature-lists/{id}", access: authed, roles: adminOrReseller, h: s.getFeatureList},
		{method: "PUT", path: "/api/v1/feature-lists/{id}", access: authed, roles: adminOrReseller, h: s.updateFeatureList},
		{method: "DELETE", path: "/api/v1/feature-lists/{id}", access: authed, roles: adminOrReseller, h: s.deleteFeatureList},
		{method: "GET", path: "/api/v1/packages/export", access: authed, roles: adminOrReseller, h: s.exportPackages},
		{method: "POST", path: "/api/v1/packages/import", access: authed, roles: adminOrReseller, h: s.importPackages},
		{method: "GET", path: "/api/v1/packages", access: authed, roles: adminOrReseller, h: s.listPackages},
		{method: "POST", path: "/api/v1/packages", access: authed, roles: adminOrReseller, h: s.createPackage},
		{method: "GET", path: "/api/v1/packages/{id}", access: authed, roles: adminOrReseller, h: s.getPackage},
		{method: "PUT", path: "/api/v1/packages/{id}", access: authed, roles: adminOrReseller, h: s.updatePackage},
		{method: "DELETE", path: "/api/v1/packages/{id}", access: authed, roles: adminOrReseller, h: s.deletePackage},

		{method: "GET", path: "/api/v1/accounts", access: authed, roles: adminOrReseller, h: s.listAccounts},
		{method: "POST", path: "/api/v1/accounts", access: authed, roles: adminOrReseller, h: s.createAccount},
		{method: "POST", path: "/api/v1/accounts/bulk", access: authed, roles: adminOrReseller, h: s.bulkAccounts},
		{method: "POST", path: "/api/v1/accounts/message", access: authed, roles: adminOrReseller, h: s.messageAccounts},
		{method: "GET", path: "/api/v1/accounts/{id}", access: authed, roles: adminOrReseller, h: s.getAccount},
		{method: "PUT", path: "/api/v1/accounts/{id}", access: authed, roles: adminOrReseller, h: s.updateAccount},
		{method: "GET", path: "/api/v1/accounts/{id}/note", access: authed, roles: adminOnly, h: s.getAccountNote},
		{method: "PUT", path: "/api/v1/accounts/{id}/note", access: authed, roles: adminOnly, h: s.putAccountNote},
		{method: "POST", path: "/api/v1/accounts/{id}/suspend", access: authed, roles: adminOrReseller, h: s.suspendAccount},
		{method: "POST", path: "/api/v1/accounts/{id}/unsuspend", access: authed, roles: adminOrReseller, h: s.unsuspendAccount},
		{method: "POST", path: "/api/v1/accounts/{id}/rename", access: authed, roles: adminOrReseller, h: s.renameAccount},
		{method: "POST", path: "/api/v1/accounts/{id}/node", access: authed, roles: adminOnly, h: s.moveAccountToNode},
		{method: "POST", path: "/api/v1/accounts/{id}/db-server", access: authed, roles: adminOnly, h: s.moveAccountDatabases},
		{method: "PUT", path: "/api/v1/accounts/{id}/demo", access: authed, roles: adminOrReseller, h: s.setAccountDemo},
		{method: "POST", path: "/api/v1/accounts/{id}/password", access: authed, roles: adminOrReseller, h: s.setAccountPassword},
		{method: "POST", path: "/api/v1/accounts/move", access: authed, roles: adminOnly, h: s.moveAccounts},
		{method: "GET", path: "/api/v1/accounts/usage", access: authed, roles: adminOrReseller, h: s.accountUsage},
		{method: "GET", path: "/api/v1/accounts/{id}/sign-in", access: authed, roles: adminOrReseller, h: s.accountSignIn},
		{method: "POST", path: "/api/v1/accounts/{id}/sign-in/require-password-change", access: authed, roles: adminOrReseller, h: s.requireAccountPasswordChange},
		{method: "POST", path: "/api/v1/accounts/{id}/sign-in/reset-2fa", access: authed, roles: adminOrReseller, h: s.resetAccountMFA},
		{method: "POST", path: "/api/v1/accounts/{id}/impersonate", access: authed, roles: adminOrReseller, h: s.impersonateAccount},
		{method: "POST", path: "/api/v1/accounts/{id}/terminate", access: authed, roles: adminOrReseller, h: s.terminateAccount},
		{method: "GET", path: "/api/v1/accounts/{id}/domains", access: authed, roles: anyAccountRole, h: s.listDomains},
		{method: "POST", path: "/api/v1/accounts/{id}/domains", access: authed, roles: adminOrUser, h: s.addDomain},
		{method: "GET", path: "/api/v1/accounts/{id}/domain-verification", access: authed, roles: adminOrUser, h: s.domainVerification},
		{method: "PUT", path: "/api/v1/domains/{id}", access: authed, roles: adminOrUser, h: s.updateDomain},
		{method: "DELETE", path: "/api/v1/domains/{id}", access: authed, roles: adminOrUser, h: s.deleteDomain},
		{method: "POST", path: "/api/v1/domains/{id}/convert", access: authed, roles: adminOrReseller, h: s.convertDomain},
		{method: "GET", path: "/api/v1/accounts/{id}/redirects", access: authed, roles: adminOrUser, h: s.listRedirects},
		{method: "POST", path: "/api/v1/domains/{id}/redirects", access: authed, roles: adminOrUser, h: s.addRedirect},
		{method: "GET", path: "/api/v1/domains/{id}/web", access: authed, roles: adminOrUser, h: s.getWebSettings},
		{method: "PUT", path: "/api/v1/domains/{id}/web", access: authed, roles: adminOrUser, h: s.putWebSettings},
		{method: "GET", path: "/api/v1/domains/{id}/custom-directives", access: authed, roles: adminOrUser, h: s.getUserDirectives},
		{method: "PUT", path: "/api/v1/domains/{id}/custom-directives", access: authed, roles: adminOrUser, h: s.putUserDirectives},
		{method: "GET", path: "/api/v1/accounts/{id}/php-extensions", access: authed, roles: adminOrUser, h: s.getPHPExtensions},
		{method: "PUT", path: "/api/v1/accounts/{id}/php-extensions", access: authed, roles: adminOrUser, h: s.putPHPExtensions},
		{method: "GET", path: "/api/v1/accounts/{id}/uptime", access: authed, roles: adminOrUser, h: s.listUptime},
		{method: "POST", path: "/api/v1/accounts/{id}/uptime", access: authed, roles: adminOrUser, h: s.createUptime},
		{method: "PUT", path: "/api/v1/accounts/{id}/uptime/{check}", access: authed, roles: adminOrUser, h: s.updateUptime},
		{method: "DELETE", path: "/api/v1/accounts/{id}/uptime/{check}", access: authed, roles: adminOrUser, h: s.deleteUptime},
		{method: "GET", path: "/api/v1/accounts/{id}/uptime/{check}/samples", access: authed, roles: adminOrUser, h: s.uptimeSamples},
		{method: "POST", path: "/api/v1/accounts/{id}/uptime/{check}/run", access: authed, roles: adminOrUser, h: s.uptimeNow},
		{method: "PUT", path: "/api/v1/domains/{id}/preview", access: authed, roles: adminOrUser, h: s.putPreview},
		{method: "PUT", path: "/api/v1/domains/{id}/env", access: authed, roles: adminOrUser, h: s.putDomainEnv},
		{method: "PUT", path: "/api/v1/domains/{id}/maintenance", access: authed, roles: adminOrUser, h: s.putMaintenance},
		{method: "GET", path: "/api/v1/domains/{id}/php", access: authed, roles: adminOrUser, h: s.getDomainPHP},
		{method: "PUT", path: "/api/v1/domains/{id}/php", access: authed, roles: adminOrUser, h: s.putDomainPHP},
		{method: "PUT", path: "/api/v1/domains/{id}/protected-dirs", access: authed, roles: adminOrUser, h: s.putProtectedDirs},
		{method: "DELETE", path: "/api/v1/redirects/{id}", access: authed, roles: adminOrUser, h: s.deleteRedirect},
		{method: "GET", path: "/api/v1/dns/zones", access: authed, roles: adminOrUser, h: s.listZones},
		{method: "GET", path: "/api/v1/dns/zones/{id}", access: authed, roles: adminOrUser, h: s.getZone},
		{method: "PUT", path: "/api/v1/dns/zones/{id}", access: authed, roles: adminOrUser, h: s.updateZone},
		{method: "GET", path: "/api/v1/dns/zones/{id}/nameservers", access: authed, roles: adminOrUser, h: s.getZoneNameservers},
		{method: "PUT", path: "/api/v1/dns/zones/{id}/nameservers", access: authed, roles: adminOrUser, h: s.putZoneNameservers},
		{method: "GET", path: "/api/v1/dns/zones/{id}/export", access: authed, roles: adminOrUser, h: s.exportZone},
		{method: "GET", path: "/api/v1/dns/zones/{id}/check", access: authed, roles: adminOrUser, h: s.checkZone},
		{method: "POST", path: "/api/v1/dns/zones/{id}/import", access: authed, roles: adminOrUser, h: s.importZone},
		{method: "POST", path: "/api/v1/dns/zones/{id}/reset", access: authed, roles: adminOrUser, h: s.resetZone},
		{method: "POST", path: "/api/v1/dns/zones/{id}/records", access: authed, roles: adminOrUser, h: s.addRecord},
		{method: "PUT", path: "/api/v1/dns/records/{id}", access: authed, roles: adminOrUser, h: s.updateRecord},
		{method: "DELETE", path: "/api/v1/dns/records/{id}", access: authed, roles: adminOrUser, h: s.deleteRecord},
		{method: "GET", path: "/api/v1/server/dns", access: authed, roles: adminOnly, h: s.getDNSSettings},
		{method: "GET", path: "/api/v1/server/ips", access: authed, roles: adminOrReseller, h: s.listServerIPs},
		{method: "GET", path: "/api/v1/server/alerts", access: authed, roles: adminOnly, h: s.listAlerts},
		{method: "POST", path: "/api/v1/server/alerts/check", access: authed, roles: adminOnly, h: s.checkAlerts},
		{method: "GET", path: "/api/v1/server/alerts/settings", access: authed, roles: adminOnly, h: s.getAlertSettings},
		{method: "PUT", path: "/api/v1/server/alerts/settings", access: authed, roles: adminOnly, h: s.putAlertSettings},
		{method: "GET", path: "/api/v1/server/alert-contacts", access: authed, roles: adminOnly, h: s.listAlertContacts},
		{method: "POST", path: "/api/v1/server/alert-contacts", access: authed, roles: adminOnly, h: s.saveAlertContact},
		{method: "PUT", path: "/api/v1/server/alert-contacts/{id}", access: authed, roles: adminOnly, h: s.saveAlertContact},
		{method: "DELETE", path: "/api/v1/server/alert-contacts/{id}", access: authed, roles: adminOnly, h: s.deleteAlertContact},
		{method: "POST", path: "/api/v1/server/alert-contacts/{id}/test", access: authed, roles: adminOnly, h: s.testAlertContact},
		{method: "POST", path: "/api/v1/server/ips", access: authed, roles: adminOnly, h: s.addServerIP},
		{method: "DELETE", path: "/api/v1/server/ips/{id}", access: authed, roles: adminOnly, h: s.removeServerIP},
		{method: "PUT", path: "/api/v1/server/ips/main", access: authed, roles: adminOrReseller, h: s.setMainIPs},
		{method: "PUT", path: "/api/v1/server/ips/{id}/reseller", access: authed, roles: adminOnly, h: s.delegateServerIP},
		{method: "PUT", path: "/api/v1/accounts/{id}/ips", access: authed, roles: adminOrReseller, h: s.assignAccountIPs},
		{method: "GET", path: "/api/v1/server/dns/orphans", access: authed, roles: adminOnly, h: s.listOrphanZones},
		{method: "DELETE", path: "/api/v1/server/dns/orphans/{name}", access: authed, roles: adminOnly, h: s.deleteOrphanZone},
		{method: "POST", path: "/api/v1/server/dns/bulk-mail-routing", access: authed, roles: adminOnly, h: s.bulkMailRouting},
		{method: "GET", path: "/api/v1/server/dns/sync", access: authed, roles: adminOnly, h: s.checkDNSSync},
		{method: "POST", path: "/api/v1/server/dns/sync", access: authed, roles: adminOnly, h: s.repairDNSSync},
		{method: "POST", path: "/api/v1/server/dns/bulk-ttl", access: authed, roles: adminOnly, h: s.bulkDNSTTL},
		{method: "PUT", path: "/api/v1/server/dns", access: authed, roles: adminOnly, h: s.saveDNSSettings},
		{method: "GET", path: "/api/v1/server/ssl", access: authed, roles: adminOnly, h: s.getSSLSettings},
		{method: "PUT", path: "/api/v1/server/ssl", access: authed, roles: adminOnly, h: s.saveSSLSettings},
		{method: "POST", path: "/api/v1/server/ssl/run", access: authed, roles: adminOnly, h: s.runAutoSSL},
		{method: "GET", path: "/api/v1/server/ssl/store", access: authed, roles: adminOnly, h: s.listStoredCerts},
		{method: "POST", path: "/api/v1/server/ssl/store", access: authed, roles: adminOnly, h: s.storeCert},
		{method: "DELETE", path: "/api/v1/server/ssl/store/{id}", access: authed, roles: adminOnly, h: s.deleteStoredCert},
		{method: "POST", path: "/api/v1/server/ssl/store/{id}/install", access: authed, roles: adminOnly, h: s.installStoredCert},
		{method: "GET", path: "/api/v1/server/tls", access: authed, roles: adminOnly, h: s.getTLS},
		{method: "GET", path: "/api/v1/accounts/{id}/lists", access: authed, roles: adminOrUser, h: s.getLists},
		{method: "POST", path: "/api/v1/accounts/{id}/lists", access: authed, roles: adminOrUser, h: s.createList},
		{method: "PUT", path: "/api/v1/accounts/{id}/lists/{list}", access: authed, roles: adminOrUser, h: s.updateList},
		{method: "DELETE", path: "/api/v1/accounts/{id}/lists/{list}", access: authed, roles: adminOrUser, h: s.deleteList},
		{method: "GET", path: "/api/v1/accounts/{id}/lists/{list}/members", access: authed, roles: adminOrUser, h: s.listMembers},
		{method: "POST", path: "/api/v1/accounts/{id}/lists/{list}/members", access: authed, roles: adminOrUser, h: s.addListMember},
		{method: "DELETE", path: "/api/v1/accounts/{id}/lists/{list}/members", access: authed, roles: adminOrUser, h: s.removeListMember},
		{method: "GET", path: "/api/v1/accounts/{id}/lists/{list}/archive", access: authed, roles: adminOrUser, h: s.listArchive},
		{method: "GET", path: "/api/v1/accounts/{id}/lists/{list}/archive/{key}", access: authed, roles: adminOrUser, h: s.listArchivePost},
		{method: "GET", path: "/api/v1/server/db-servers", access: authed, roles: adminOnly, h: s.listDBServers},
		{method: "POST", path: "/api/v1/server/db-servers", access: authed, roles: adminOnly, h: s.createDBServer},
		{method: "POST", path: "/api/v1/server/db-servers/test", access: authed, roles: adminOnly, h: s.testDBServer},
		{method: "PUT", path: "/api/v1/server/db-servers/{id}", access: authed, roles: adminOnly, h: s.updateDBServer},
		{method: "DELETE", path: "/api/v1/server/db-servers/{id}", access: authed, roles: adminOnly, h: s.deleteDBServer},
		{method: "PUT", path: "/api/v1/server/db-default", access: authed, roles: adminOnly, h: s.setDBServerDefault},
		{method: "GET", path: "/api/v1/server/nodes", access: authed, roles: adminOnly, h: s.listNodes},
		{method: "POST", path: "/api/v1/server/nodes", access: authed, roles: adminOnly, h: s.createNode},
		{method: "PUT", path: "/api/v1/server/nodes/{id}", access: authed, roles: adminOnly, h: s.updateNode},
		{method: "DELETE", path: "/api/v1/server/nodes/{id}", access: authed, roles: adminOnly, h: s.deleteNode},
		{method: "POST", path: "/api/v1/server/nodes/{id}/bundle", access: authed, roles: adminOnly, h: s.reissueNode},
		{method: "POST", path: "/api/v1/server/nodes/{id}/check", access: authed, roles: adminOnly, h: s.checkNode},
		{method: "GET", path: "/api/v1/server/plugins", access: authed, roles: adminOnly, h: s.listPlugins},
		{method: "POST", path: "/api/v1/server/plugins", access: authed, roles: adminOnly, h: s.installPlugin},
		{method: "GET", path: "/api/v1/server/plugin-catalog", access: authed, roles: adminOnly, h: s.pluginCatalog},
		{method: "POST", path: "/api/v1/server/plugin-catalog/{id}/install", access: authed, roles: adminOnly, h: s.installCatalogPlugin},
		{method: "GET", path: "/api/v1/integrations/{id}/download", access: authed, roles: adminOrReseller, h: s.downloadIntegration},
		{method: "PUT", path: "/api/v1/server/plugins/{id}", access: authed, roles: adminOnly, h: s.setPluginEnabled},
		{method: "DELETE", path: "/api/v1/server/plugins/{id}", access: authed, h: s.uninstallPlugin, roles: adminOnly},
		{method: "GET", path: "/api/v1/me/plugins", access: authed, h: s.myPlugins},
		{method: "POST", path: "/api/v1/me/plugins/{id}/open", access: authed, h: s.openPlugin},
		{method: "GET", path: "/api/v1/server/mysql/upgrade", access: authed, roles: adminOnly, h: s.getDBUpgrade},
		{method: "POST", path: "/api/v1/server/mysql/upgrade", access: authed, roles: adminOnly, h: s.startDBUpgrade},
		{method: "GET", path: "/api/v1/server/mysql/processes", access: authed, roles: adminOnly, h: s.listMySQLProcesses},
		{method: "POST", path: "/api/v1/server/mysql/processes/{id}/kill", access: authed, roles: adminOnly, h: s.killMySQLProcess},
		{method: "GET", path: "/api/v1/server/mysql/slow-log", access: authed, roles: adminOnly, h: s.getMySQLSlowLog},
		{method: "GET", path: "/api/v1/server/mysql/settings", access: authed, roles: adminOnly, h: s.getMySQL},
		{method: "PUT", path: "/api/v1/server/mysql/settings", access: authed, roles: adminOnly, h: s.putMySQL},
		{method: "PUT", path: "/api/v1/server/tls", access: authed, roles: adminOnly, h: s.putTLS},
		{method: "GET", path: "/api/v1/ssl/certificates", access: authed, roles: adminOrUser, h: s.listCertificates},
		{method: "GET", path: "/api/v1/accounts/{id}/ssl", access: authed, roles: adminOrUser, h: s.accountSSL},
		{method: "POST", path: "/api/v1/accounts/{id}/ssl/run", access: authed, roles: adminOrUser, h: s.runAutoSSL},
		{method: "PUT", path: "/api/v1/domains/{id}/ssl", access: authed, roles: adminOrUser, h: s.setDomainSSL},
		{method: "GET", path: "/api/v1/domains/{id}/pointing", access: authed, roles: adminOrUser, h: s.domainPointing},
		{method: "PUT", path: "/api/v1/domains/{id}/certificate", access: authed, roles: adminOrUser, h: s.uploadCertificate},
		{method: "DELETE", path: "/api/v1/domains/{id}/certificate", access: authed, roles: adminOrUser, h: s.deleteCertificate},
		{method: "POST", path: "/api/v1/domains/{id}/certificate/csr", access: authed, roles: adminOrUser, h: s.makeCSR},
		{method: "POST", path: "/api/v1/domains/{id}/certificate/self-signed", access: authed, roles: adminOrUser, h: s.selfSigned},
		{method: "GET", path: "/api/v1/accounts/{id}/databases", access: authed, roles: adminOrUser, h: s.databasesOverview},
		{method: "POST", path: "/api/v1/accounts/{id}/databases", access: authed, roles: adminOrUser, h: s.createDatabase},
		{method: "GET", path: "/api/v1/accounts/{id}/database-remote", access: authed, roles: adminOrUser, h: s.getDBRemote},
		{method: "PUT", path: "/api/v1/accounts/{id}/database-remote", access: authed, roles: adminOrUser, h: s.putDBRemote},
		{method: "POST", path: "/api/v1/accounts/{id}/database-wizard", access: authed, roles: adminOrUser, h: s.databaseWizard},
		{method: "PUT", path: "/api/v1/databases/{id}", access: authed, roles: adminOrUser, h: s.renameDatabase},
		{method: "DELETE", path: "/api/v1/databases/{id}", access: authed, roles: adminOrUser, h: s.deleteDatabase},
		{method: "POST", path: "/api/v1/databases/{id}/maintain", access: authed, roles: adminOrUser, h: s.maintainDatabase},
		{method: "POST", path: "/api/v1/databases/{id}/export", access: authed, roles: adminOrUser, h: s.exportDatabase},
		{method: "POST", path: "/api/v1/databases/{id}/import", access: authed, roles: adminOrUser, h: s.importDatabase},
		{method: "POST", path: "/api/v1/accounts/{id}/database-users", access: authed, roles: adminOrUser, h: s.createDBUser},
		{method: "PUT", path: "/api/v1/database-users/{id}/password", access: authed, roles: adminOrUser, h: s.setDBUserPassword},
		{method: "DELETE", path: "/api/v1/database-users/{id}", access: authed, roles: adminOrUser, h: s.deleteDBUser},
		{method: "PUT", path: "/api/v1/database-users/{id}/grants/{database_id}", access: authed, roles: adminOrUser, h: s.setDBGrant},
		{method: "DELETE", path: "/api/v1/database-users/{id}/grants/{database_id}", access: authed, roles: adminOrUser, h: s.revokeDBGrant},
		{method: "POST", path: "/api/v1/accounts/{id}/phpmyadmin", access: authed, roles: adminOrUser, h: s.phpMyAdminSignon},
		{method: "POST", path: "/api/v1/accounts/{id}/adminer", access: authed, roles: adminOrUser, h: s.adminerSignon},
		{method: "GET", path: "/api/v1/server/mysql", access: authed, roles: adminOnly, h: s.mysqlStatus},
		{method: "PUT", path: "/api/v1/server/mysql/root-password", access: authed, roles: adminOnly, h: s.setMySQLRootPassword},
		{method: "PUT", path: "/api/v1/server/mysql/remote", access: authed, roles: adminOnly, h: s.setMySQLRemote},
		{method: "GET", path: "/api/v1/server/mysql/map", access: authed, roles: adminOnly, h: s.databaseMap},
		{method: "POST", path: "/api/v1/server/mysql/map/repair", access: authed, roles: adminOnly, h: s.repairMissingDatabases},
		{method: "DELETE", path: "/api/v1/server/mysql/orphans/{kind}/{name}", access: authed, roles: adminOnly, h: s.dropOrphanDatabase},
		{method: "GET", path: "/api/v1/mailboxes/{id}/filters", access: authed, roles: adminOrUser, h: s.getFilters},
		{method: "PUT", path: "/api/v1/mailboxes/{id}/filters", access: authed, roles: adminOrUser, h: s.putFilters},
		{method: "GET", path: "/api/v1/mailboxes/{id}/spam", access: authed, roles: adminOrUser, h: s.getSpam},
		{method: "PUT", path: "/api/v1/mailboxes/{id}/spam", access: authed, roles: adminOrUser, h: s.putSpam},
		{method: "GET", path: "/api/v1/accounts/{id}/mail", access: authed, roles: adminOrUser, h: s.mailOverview},
		{method: "GET", path: "/api/v1/accounts/{id}/mail/filters", access: authed, roles: adminOrUser, h: s.getAccountFilters},
		{method: "PUT", path: "/api/v1/accounts/{id}/mail/filters", access: authed, roles: adminOrUser, h: s.putAccountFilters},
		{method: "GET", path: "/api/v1/accounts/{id}/mail/deliveries", access: authed, roles: adminOrUser, h: s.mailDeliveries},
		{method: "POST", path: "/api/v1/accounts/{id}/mailboxes", access: authed, roles: adminOrUser, h: s.createMailbox},
		{method: "POST", path: "/api/v1/accounts/{id}/mail/import", access: authed, roles: adminOrUser, h: s.importMail},
		{method: "PUT", path: "/api/v1/mailboxes/{id}", access: authed, roles: adminOrUser, h: s.updateMailbox},
		{method: "PUT", path: "/api/v1/mailboxes/{id}/password", access: authed, roles: adminOrUser, h: s.setMailboxPassword},
		{method: "GET", path: "/api/v1/mailboxes/{id}/usage", access: authed, roles: adminOrUser, h: s.mailboxUsage},
		{method: "GET", path: "/api/v1/mailboxes/{id}/profile", access: authed, roles: adminOrUser, h: s.mailboxProfile},
		{method: "POST", path: "/api/v1/mailboxes/{id}/cleanup", access: authed, roles: adminOrUser, h: s.mailboxCleanup},
		{method: "DELETE", path: "/api/v1/mailboxes/{id}", access: authed, roles: adminOrUser, h: s.deleteMailbox},
		{method: "PUT", path: "/api/v1/mailboxes/{id}/autoresponder", access: authed, roles: adminOrUser, h: s.setAutoresponder},
		{method: "DELETE", path: "/api/v1/mailboxes/{id}/autoresponder", access: authed, roles: adminOrUser, h: s.deleteAutoresponder},
		{method: "POST", path: "/api/v1/mailboxes/{id}/webmail", access: authed, roles: adminOrUser, h: s.webmailSignon},
		{method: "POST", path: "/api/v1/accounts/{id}/forwarders", access: authed, roles: adminOrUser, h: s.createForwarder},
		{method: "DELETE", path: "/api/v1/forwarders/{id}", access: authed, roles: adminOrUser, h: s.deleteForwarder},
		{method: "PUT", path: "/api/v1/domains/{id}/mail/catch-all", access: authed, roles: adminOrUser, h: s.setCatchAll},
		{method: "PUT", path: "/api/v1/domains/{id}/mail/forward", access: authed, roles: adminOrUser, h: s.setDomainForward},
		{method: "GET", path: "/api/v1/domains/{id}/mail/deliverability", access: authed, roles: adminOrUser, h: s.mailDeliverability},
		{method: "POST", path: "/api/v1/domains/{id}/mail/repair", access: authed, roles: adminOrUser, h: s.repairMailDNS},
		{method: "GET", path: "/api/v1/server/mail/deliverability", access: authed, roles: adminOnly, h: s.mailDeliverabilityAll},
		{method: "POST", path: "/api/v1/server/mail/repair-permissions", access: authed, roles: adminOnly, h: s.repairMailPermissions},
		{method: "GET", path: "/api/v1/server/mail/trace", access: authed, roles: adminOnly, h: s.traceMail},
		{method: "GET", path: "/api/v1/server/mail/stats", access: authed, roles: adminOnly, h: s.getMailStatistics},
		{method: "GET", path: "/api/v1/server/mail/deliveries", access: authed, roles: adminOnly, h: s.allMailDeliveries},
		{method: "GET", path: "/api/v1/server/mail/holds", access: authed, roles: adminOnly, h: s.mailHolds},
		{method: "PUT", path: "/api/v1/server/mail/holds/settings", access: authed, roles: adminOnly, h: s.putMailHoldSettings},
		{method: "PUT", path: "/api/v1/accounts/{id}/mail-hold", access: authed, roles: adminOnly, h: s.holdAccountMail},
		{method: "DELETE", path: "/api/v1/accounts/{id}/mail-hold", access: authed, roles: adminOnly, h: s.releaseAccountMail},
		{method: "POST", path: "/api/v1/server/mail/repair-all", access: authed, roles: adminOnly, h: s.repairAllMailDNS},
		{method: "GET", path: "/api/v1/server/mail", access: authed, roles: adminOnly, h: s.getMailSettings},
		{method: "GET", path: "/api/v1/server/mail/antivirus", access: authed, roles: adminOnly, h: s.mailAntivirus},
		{method: "PUT", path: "/api/v1/server/mail", access: authed, roles: adminOnly, h: s.putMailSettings},
		{method: "GET", path: "/api/v1/server/firewall", access: authed, roles: adminOnly, h: s.getFirewall},
		{method: "PUT", path: "/api/v1/server/firewall", access: authed, roles: adminOnly, h: s.putFirewall},
		{method: "POST", path: "/api/v1/server/firewall/bans", access: authed, roles: adminOnly, h: s.banIP},
		{method: "DELETE", path: "/api/v1/server/firewall/bans/{id}", access: authed, roles: adminOnly, h: s.unbanIP},
		{method: "GET", path: "/api/v1/server/mail/queue", access: authed, roles: adminOnly, h: s.mailQueue},
		{method: "POST", path: "/api/v1/server/mail/queue", access: authed, roles: adminOnly, h: s.mailQueueAction},
		{method: "GET", path: "/api/v1/messages/welcome", access: authed, roles: adminOrReseller, h: s.getWelcome},
		{method: "GET", path: "/api/v1/announcements", access: authed, roles: adminOrReseller, h: s.listAnnouncements},
		{method: "GET", path: "/api/v1/branding", access: public, h: s.publicBranding},
		{method: "GET", path: "/api/v1/openapi.json", access: public, h: s.openAPI},
		{method: "GET", path: "/api/v1/audit", access: authed, roles: adminOnly, h: s.auditLog},
		{method: "GET", path: "/api/v1/audit/verify", access: authed, roles: adminOnly, h: s.auditVerify},
		{method: "GET", path: "/api/v1/branding/assets/{owner}/{name}", access: public, h: s.brandingAsset},
		{method: "GET", path: "/api/v1/me/branding", access: authed, h: s.myBranding},
		{method: "GET", path: "/api/v1/skeleton", access: authed, roles: adminOrReseller, h: s.getSkeleton},
		{method: "PUT", path: "/api/v1/skeleton", access: authed, roles: adminOrReseller, h: s.putSkeleton},
		{method: "DELETE", path: "/api/v1/skeleton", access: authed, roles: adminOrReseller, h: s.deleteSkeleton},
		{method: "GET", path: "/api/v1/site", access: authed, roles: adminOrReseller, h: s.getSite},
		{method: "PUT", path: "/api/v1/site", access: authed, roles: adminOrReseller, h: s.putSite},
		{method: "POST", path: "/api/v1/site/publish", access: authed, roles: adminOrReseller, h: s.publishSite},
		{method: "POST", path: "/api/v1/site/revert", access: authed, roles: adminOrReseller, h: s.revertSite},
		{method: "PUT", path: "/api/v1/site/options", access: authed, roles: adminOrReseller, h: s.putSiteOptions},
		{method: "GET", path: "/api/v1/site/preview", access: authed, roles: adminOrReseller, h: s.previewSite},
		{method: "GET", path: "/api/v1/site/themes", access: authed, roles: adminOrReseller, h: s.listSiteThemes},
		{method: "POST", path: "/api/v1/site/themes", access: authed, roles: adminOnly, h: s.uploadSiteTheme},
		{method: "DELETE", path: "/api/v1/site/themes/{id}", access: authed, roles: adminOnly, h: s.deleteSiteTheme},
		{method: "GET", path: "/api/v1/site/themes/{id}/download", access: authed, roles: adminOrReseller, h: s.downloadSiteTheme},
		{method: "POST", path: "/api/v1/site/images", access: authed, roles: adminOrReseller, h: s.uploadSiteImage},
		{method: "DELETE", path: "/api/v1/site/images/{id}", access: authed, roles: adminOrReseller, h: s.deleteSiteImage},
		{method: "GET", path: "/api/v1/site/incidents", access: authed, roles: adminOrReseller, h: s.listIncidents},
		{method: "POST", path: "/api/v1/site/incidents", access: authed, roles: adminOrReseller, h: s.saveIncident},
		{method: "PUT", path: "/api/v1/site/incidents/{id}", access: authed, roles: adminOrReseller, h: s.saveIncident},
		{method: "DELETE", path: "/api/v1/site/incidents/{id}", access: authed, roles: adminOrReseller, h: s.deleteIncident},
		{method: "GET", path: "/api/v1/branding/settings", access: authed, roles: adminOrReseller, h: s.getBrandingSettings},
		{method: "PUT", path: "/api/v1/branding/settings", access: authed, roles: adminOrReseller, h: s.putBrandingSettings},
		{method: "PUT", path: "/api/v1/branding/settings/{image}", access: authed, roles: adminOrReseller, h: s.putBrandingImage},
		{method: "DELETE", path: "/api/v1/branding/settings/{image}", access: authed, roles: adminOrReseller, h: s.deleteBrandingImage},
		{method: "POST", path: "/api/v1/announcements", access: authed, roles: adminOrReseller, h: s.saveAnnouncement},
		{method: "PUT", path: "/api/v1/announcements/{id}", access: authed, roles: adminOrReseller, h: s.saveAnnouncement},
		{method: "DELETE", path: "/api/v1/announcements/{id}", access: authed, roles: adminOrReseller, h: s.deleteAnnouncement},
		{method: "GET", path: "/api/v1/me/announcements", access: authed, h: s.myAnnouncements},
		{method: "POST", path: "/api/v1/me/announcements/{id}/dismiss", access: authed, h: s.dismissAnnouncement},
		{method: "PUT", path: "/api/v1/messages/welcome", access: authed, roles: adminOrReseller, h: s.putWelcome},
		{method: "GET", path: "/api/v1/messages/notices", access: authed, roles: adminOrReseller, h: s.listNotices},
		{method: "PUT", path: "/api/v1/messages/notices/{kind}", access: authed, roles: adminOrReseller, h: s.putNotice},
		{method: "POST", path: "/api/v1/messages/broadcast", access: authed, roles: adminOrReseller, h: s.broadcast},
		{method: "POST", path: "/api/v1/messages/preview", access: authed, roles: adminOrReseller, h: s.previewMessage},
		{method: "POST", path: "/api/v1/messages/test", access: authed, roles: adminOrReseller, h: s.testMessage},
		{method: "GET", path: "/api/v1/resellers", access: authed, roles: adminOnly, h: s.listResellers},
		{method: "POST", path: "/api/v1/resellers", access: authed, roles: adminOnly, h: s.createReseller},
		{method: "PUT", path: "/api/v1/resellers/{id}/limits", access: authed, roles: adminOnly, h: s.setResellerLimits},
		{method: "POST", path: "/api/v1/resellers/{id}/suspend", access: authed, roles: adminOnly, h: s.suspendReseller},
		{method: "POST", path: "/api/v1/resellers/{id}/unsuspend", access: authed, roles: adminOnly, h: s.unsuspendReseller},
		{method: "GET", path: "/api/v1/reseller/nameservers", access: authed, roles: resellerOnly, h: s.getResellerNameservers},
		{method: "PUT", path: "/api/v1/reseller/nameservers", access: authed, roles: resellerOnly, h: s.putResellerNameservers},
		{method: "GET", path: "/api/v1/reseller/dns-template", access: authed, roles: resellerOnly, h: s.getResellerDNSTemplate},
		{method: "PUT", path: "/api/v1/reseller/dns-template", access: authed, roles: resellerOnly, h: s.putResellerDNSTemplate},
		{method: "GET", path: "/api/v1/reseller/overview", access: authed, roles: resellerOnly, h: s.resellerOverview},
		{method: "GET", path: "/api/v1/server/settings", access: authed, roles: adminOnly, h: s.getSettings},
		{method: "PUT", path: "/api/v1/server/settings", access: authed, roles: adminOnly, h: s.putSettings},
		{method: "GET", path: "/api/v1/server/setup", access: authed, roles: adminOnly, h: s.getSetup},
		{method: "PUT", path: "/api/v1/server/setup", access: authed, roles: adminOnly, h: s.putSetup},
		{method: "PUT", path: "/api/v1/server/hostname", access: authed, roles: adminOnly, h: s.putHostname},
		{method: "GET", path: "/api/v1/server/updates", access: authed, roles: adminOnly, h: s.getUpdates},
		{method: "POST", path: "/api/v1/server/reboot", access: authed, roles: adminOnly, h: s.postReboot},
		{method: "POST", path: "/api/v1/server/rebuild", access: authed, roles: adminOnly, h: s.postRebuild},
		{method: "GET", path: "/api/v1/server/backups", access: authed, roles: adminOnly, h: s.orphanBackups},
		{method: "POST", path: "/api/v1/server/backups/{id}/restore", access: authed, roles: adminOnly, h: s.restoreBackup},
		{method: "GET", path: "/api/v1/server/status", access: authed, roles: adminOnly, h: s.serverStatus},
		{method: "GET", path: "/api/v1/server/metrics", access: authed, roles: adminOnly, h: s.serverMetrics},
		{method: "GET", path: "/api/v1/accounts/{id}/usage-history", access: authed, roles: anyAccountRole, h: s.getUsageHistory},
		{method: "GET", path: "/api/v1/accounts/{id}/resources", access: authed, roles: adminOrUser, h: s.getAccountResources},
		{method: "GET", path: "/api/v1/server/resources", access: authed, roles: adminOnly, h: s.getServerResources},
		{method: "POST", path: "/api/v1/server/resources/sample", access: authed, roles: adminOnly, h: s.sampleServerResources},
		{method: "GET", path: "/api/v1/staff", access: authed, roles: adminOnly, h: s.listStaff},
		{method: "POST", path: "/api/v1/staff", access: authed, roles: adminOnly, h: s.addStaff},
		{method: "PUT", path: "/api/v1/staff/{id}", access: authed, roles: adminOnly, h: s.updateStaff},
		{method: "DELETE", path: "/api/v1/staff/{id}", access: authed, roles: adminOnly, h: s.deleteStaff},
		{method: "GET", path: "/api/v1/languages", access: public, h: s.publicLanguages},
		{method: "GET", path: "/api/v1/languages/{code}/strings", access: public, h: s.publicLanguageStrings},
		{method: "GET", path: "/api/v1/server/languages", access: authed, roles: adminOnly, h: s.listLanguages},
		{method: "GET", path: "/api/v1/server/languages/{code}", access: authed, roles: adminOnly, h: s.getLanguage},
		{method: "PUT", path: "/api/v1/server/languages/{code}", access: authed, roles: adminOnly, h: s.putLanguage},
		{method: "DELETE", path: "/api/v1/server/languages/{code}", access: authed, roles: adminOnly, h: s.deleteLanguage},
		{method: "GET", path: "/api/v1/server/hooks", access: authed, roles: adminOnly, h: s.listHooks},
		{method: "GET", path: "/api/v1/server/overrides", access: authed, roles: adminOnly, h: s.listOverrides},
		{method: "GET", path: "/api/v1/server/overrides/{id}", access: authed, roles: adminOnly, h: s.getOverride},
		{method: "PUT", path: "/api/v1/server/overrides/{id}", access: authed, roles: adminOnly, h: s.putOverride},
		{method: "GET", path: "/api/v1/server/advisor", access: authed, roles: adminOnly, h: s.getAdvisor},
		{method: "GET", path: "/api/v1/accounts/{id}/ddns", access: authed, roles: adminOrUser, h: s.listDDNS},
		{method: "POST", path: "/api/v1/accounts/{id}/ddns", access: authed, roles: adminOrUser, h: s.createDDNS},
		{method: "POST", path: "/api/v1/ddns/{id}/token", access: authed, roles: adminOrUser, h: s.renewDDNS},
		{method: "PUT", path: "/api/v1/ddns/{id}", access: authed, roles: adminOrUser, h: s.changeDDNS},
		{method: "DELETE", path: "/api/v1/ddns/{id}", access: authed, roles: adminOrUser, h: s.deleteDDNS},
		{method: "GET", path: "/api/v1/ddns/{id}/history", access: authed, roles: adminOrUser, h: s.ddnsHistory},
		{method: "GET", path: "/api/v1/ddns/update", access: public, h: s.ddnsUpdate},
		{method: "POST", path: "/api/v1/ddns/update", access: public, h: s.ddnsUpdate},
		{method: "GET", path: "/api/v1/accounts/{id}/team", access: authed, roles: adminOrUser, h: s.listTeam},
		{method: "POST", path: "/api/v1/accounts/{id}/team", access: authed, roles: adminOrUser, h: s.addTeamMember},
		{method: "PUT", path: "/api/v1/team/{id}", access: authed, roles: adminOrUser, h: s.updateTeamMember},
		{method: "DELETE", path: "/api/v1/team/{id}", access: authed, roles: adminOrUser, h: s.removeTeamMember},
		{method: "POST", path: "/api/v1/server/advisor/{id}/fix", access: authed, roles: adminOnly, h: s.fixAdvisor},
		{method: "GET", path: "/api/v1/server/services", access: authed, roles: adminOnly, h: s.listServices},
		{method: "GET", path: "/api/v1/server/services/restarts", access: authed, roles: adminOnly, h: s.serviceRestarts},
		{method: "POST", path: "/api/v1/server/services/{id}/{action}", access: authed, roles: adminOnly, h: s.serviceAction},
		{method: "GET", path: "/api/v1/server/services/{id}/log", access: authed, roles: adminOnly, h: s.serviceLog},
		{method: "GET", path: "/api/v1/server/jobs", access: authed, roles: adminOnly, h: s.listJobs},
		{method: "POST", path: "/api/v1/server/jobs/{id}/cancel", access: authed, roles: adminOnly, h: s.cancelJob},
		{method: "POST", path: "/api/v1/server/jobs/{id}/retry", access: authed, roles: adminOnly, h: s.retryJob},
		{method: "GET", path: "/api/v1/server/sessions", access: authed, roles: adminOnly, h: s.allSessions},
		{method: "DELETE", path: "/api/v1/server/sessions/{id}", access: authed, roles: adminOnly, h: s.revokeAnySession},
		{method: "GET", path: "/api/v1/server/logins", access: authed, roles: adminOnly, h: s.loginHistory},
		{method: "GET", path: "/api/v1/accounts/{id}/backups", access: authed, roles: anyAccountRole, h: s.backupsOverview},
		{method: "POST", path: "/api/v1/accounts/{id}/backups", access: authed, roles: anyAccountRole, h: s.createBackup},
		{method: "DELETE", path: "/api/v1/backups/{id}", access: authed, roles: anyAccountRole, h: s.deleteBackup},
		{method: "GET", path: "/api/v1/backups/{id}/download", access: authed, roles: anyAccountRole, h: s.downloadBackup},
		{method: "GET", path: "/api/v1/backups/{id}/browse", access: authed, roles: anyAccountRole, h: s.browseBackup},
		{method: "POST", path: "/api/v1/backups/{id}/restore-files", access: authed, roles: anyAccountRole, h: s.restoreBackupFiles},
		{method: "GET", path: "/api/v1/server/backup-destinations", access: authed, roles: adminOnly, h: s.listDestinations},
		{method: "POST", path: "/api/v1/server/backup-destinations", access: authed, roles: adminOnly, h: s.createDestination},
		{method: "PUT", path: "/api/v1/server/backup-destinations/{id}", access: authed, roles: adminOnly, h: s.updateDestination},
		{method: "DELETE", path: "/api/v1/server/backup-destinations/{id}", access: authed, roles: adminOnly, h: s.deleteDestination},
		{method: "POST", path: "/api/v1/server/backup-destinations/{id}/test", access: authed, roles: adminOnly, h: s.testDestination},
		{method: "GET", path: "/api/v1/backup-destinations", access: authed, roles: resellerOrUser, h: s.listDestinations},
		{method: "POST", path: "/api/v1/backup-destinations", access: authed, roles: resellerOrUser, h: s.createDestination},
		{method: "PUT", path: "/api/v1/backup-destinations/{id}", access: authed, roles: resellerOrUser, h: s.updateDestination},
		{method: "DELETE", path: "/api/v1/backup-destinations/{id}", access: authed, roles: resellerOrUser, h: s.deleteDestination},
		{method: "POST", path: "/api/v1/backup-destinations/{id}/test", access: authed, roles: resellerOrUser, h: s.testDestination},
		{method: "GET", path: "/api/v1/backup-schedule", access: authed, roles: resellerOrUser, h: s.getOwnBackupSchedule},
		{method: "PUT", path: "/api/v1/backup-schedule", access: authed, roles: resellerOrUser, h: s.putOwnBackupSchedule},
		{method: "GET", path: "/api/v1/server/backup-destinations/{id}/files", access: authed, roles: adminOnly, h: s.destinationFiles},
		{method: "POST", path: "/api/v1/server/backup-destinations/{id}/fetch", access: authed, roles: adminOnly, h: s.fetchFromDestination},
		{method: "POST", path: "/api/v1/backups/{id}/upload", access: authed, roles: anyAccountRole, h: s.sendToDestination},
		{method: "GET", path: "/api/v1/server/backups/system", access: authed, roles: adminOnly, h: s.listSystemBackups},
		{method: "POST", path: "/api/v1/server/backups/system", access: authed, roles: adminOnly, h: s.createSystemBackup},
		{method: "DELETE", path: "/api/v1/server/backups/system/{id}", access: authed, roles: adminOnly, h: s.deleteSystemBackup},
		{method: "GET", path: "/api/v1/server/backups/system/{id}/download", access: authed, roles: adminOnly, h: s.downloadSystemBackup},
		{method: "GET", path: "/api/v1/server/backups/report", access: authed, roles: adminOnly, h: s.backupReport},
		{method: "GET", path: "/api/v1/server/backups/schedule", access: authed, roles: adminOnly, h: s.getBackupSchedule},
		{method: "PUT", path: "/api/v1/server/backups/schedule", access: authed, roles: adminOnly, h: s.putBackupSchedule},
		{method: "GET", path: "/api/v1/accounts/{id}/stats/bandwidth", access: authed, roles: adminOrUser, h: s.bandwidth},
		{method: "GET", path: "/api/v1/accounts/{id}/stats/visitors", access: authed, roles: adminOrUser, h: s.visitorReport},
		{method: "GET", path: "/api/v1/accounts/{id}/logs/{kind}", access: authed, roles: adminOrUser, h: s.tailLog},
		{method: "GET", path: "/api/v1/accounts/{id}/logs/{kind}/download", access: authed, roles: adminOrUser, h: s.downloadLog},
		{method: "GET", path: "/api/v1/accounts/{id}/cron", access: authed, roles: adminOrUser, h: s.cronOverview},
		{method: "GET", path: "/api/v1/accounts/{id}/ssh-keys", access: authed, roles: adminOrUser, h: s.sshOverview},
		{method: "POST", path: "/api/v1/accounts/{id}/ssh-keys", access: authed, roles: adminOrUser, h: s.addSSHKey},
		{method: "POST", path: "/api/v1/accounts/{id}/ssh-keys/generate", access: authed, roles: adminOrUser, h: s.generateSSHKey},
		{method: "DELETE", path: "/api/v1/ssh-keys/{id}", access: authed, roles: adminOrUser, h: s.deleteSSHKey},
		{method: "GET", path: "/api/v1/accounts/{id}/terminal", access: authed, roles: adminOrUser, h: s.openTerminal},
		{method: "GET", path: "/api/v1/tools/actions", access: authed, roles: adminOrUser, h: s.toolActions},
		{method: "GET", path: "/api/v1/accounts/{id}/git", access: authed, roles: adminOrUser, h: s.listGitRepos},
		{method: "POST", path: "/api/v1/accounts/{id}/git", access: authed, roles: adminOrUser, h: s.createGitRepo},
		{method: "PUT", path: "/api/v1/git/{id}", access: authed, roles: adminOrUser, h: s.updateGitRepo},
		{method: "GET", path: "/api/v1/accounts/{id}/apps", access: authed, roles: adminOrUser, h: s.listApps},
		{method: "GET", path: "/api/v1/app-catalog", access: authed, h: s.appCatalog},
		{method: "GET", path: "/api/v1/accounts/{id}/waf", access: authed, roles: adminOrUser, h: s.getWAF},
		{method: "GET", path: "/api/v1/accounts/{id}/redis", access: authed, roles: adminOrUser, h: s.getRedis},
		{method: "PUT", path: "/api/v1/accounts/{id}/redis", access: authed, roles: adminOrUser, h: s.setRedis},
		{method: "POST", path: "/api/v1/accounts/{id}/redis/flush", access: authed, roles: adminOrUser, h: s.flushRedis},
		{method: "GET", path: "/api/v1/accounts/{id}/malware", access: authed, roles: adminOrUser, h: s.getAccountMalware},
		{method: "POST", path: "/api/v1/accounts/{id}/malware/scans", access: authed, roles: adminOrUser, h: s.startMalwareScan},
		{method: "POST", path: "/api/v1/malware/findings/{id}/quarantine", access: authed, roles: adminOrUser, h: s.quarantineMalware},
		{method: "POST", path: "/api/v1/malware/findings/{id}/restore", access: authed, roles: adminOrUser, h: s.restoreMalware},
		{method: "DELETE", path: "/api/v1/malware/findings/{id}", access: authed, roles: adminOrUser, h: s.deleteMalware},
		{method: "GET", path: "/api/v1/server/malware", access: authed, roles: adminOnly, h: s.getServerMalware},
		{method: "POST", path: "/api/v1/server/malware/scans", access: authed, roles: adminOnly, h: s.scanAllMalware},
		{method: "GET", path: "/api/v1/accounts/{id}/waf/log", access: authed, roles: adminOrUser, h: s.accountWAFLog},
		{method: "PUT", path: "/api/v1/domains/{id}/waf", access: authed, roles: adminOrUser, h: s.setWAF},
		{method: "GET", path: "/api/v1/server/waf/log", access: authed, roles: adminOnly, h: s.serverWAFLog},
		{method: "GET", path: "/api/v1/imports/files", access: authed, roles: adminOnly, h: s.importFiles},
		{method: "GET", path: "/api/v1/transfers/sources", access: authed, roles: adminOnly, h: s.listTransferSources},
		{method: "POST", path: "/api/v1/transfers/sources", access: authed, roles: adminOnly, h: s.addTransferSource},
		{method: "DELETE", path: "/api/v1/transfers/sources/{id}", access: authed, roles: adminOnly, h: s.deleteTransferSource},
		{method: "POST", path: "/api/v1/transfers/sources/{id}/test", access: authed, roles: adminOnly, h: s.testTransferSource},
		{method: "POST", path: "/api/v1/transfers/sources/{id}/forget-host-key", access: authed, roles: adminOnly, h: s.forgetTransferHostKey},
		{method: "GET", path: "/api/v1/transfers", access: authed, roles: adminOnly, h: s.listTransfers},
		{method: "POST", path: "/api/v1/transfers", access: authed, roles: adminOnly, h: s.startTransfers},
		{method: "DELETE", path: "/api/v1/imports/files/{name}", access: authed, roles: adminOnly, h: s.deleteImportFile},
		{method: "POST", path: "/api/v1/imports/uploads", access: authed, roles: adminOnly, h: s.startImportUpload},
		{method: "PUT", path: "/api/v1/imports/uploads/{id}", access: authed, roles: adminOnly, h: s.writeImportUpload},
		{method: "POST", path: "/api/v1/imports/uploads/{id}/finish", access: authed, roles: adminOnly, h: s.finishImportUpload},
		{method: "DELETE", path: "/api/v1/imports/uploads/{id}", access: authed, roles: adminOnly, h: s.abortImportUpload},
		{method: "POST", path: "/api/v1/imports/fetch", access: authed, roles: adminOnly, h: s.fetchImport},
		{method: "POST", path: "/api/v1/imports/inspect", access: authed, roles: adminOnly, h: s.importInspect},
		{method: "GET", path: "/api/v1/imports", access: authed, roles: adminOnly, h: s.listImports},
		{method: "POST", path: "/api/v1/imports", access: authed, roles: adminOnly, h: s.startImport},
		{method: "GET", path: "/api/v1/imports/{id}", access: authed, roles: adminOnly, h: s.getImport},
		{method: "GET", path: "/api/v1/accounts/{id}/wordpress", access: authed, roles: adminOrUser, h: s.listWordPress},
		{method: "GET", path: "/api/v1/accounts/{id}/wordpress/details", access: authed, roles: adminOrUser, h: s.wordPressDetails},
		{method: "POST", path: "/api/v1/accounts/{id}/wordpress/actions", access: authed, roles: adminOrUser, h: s.wordPressAction},
		{method: "GET", path: "/api/v1/app-installs", access: authed, roles: adminOrReseller, h: s.listAllAppInstalls},
		{method: "GET", path: "/api/v1/accounts/{id}/app-installs", access: authed, roles: anyAccountRole, h: s.listAppInstalls},
		{method: "POST", path: "/api/v1/accounts/{id}/app-installs", access: authed, roles: anyAccountRole, h: s.installFromRecipe},
		{method: "POST", path: "/api/v1/app-installs/{id}/update", access: authed, roles: anyAccountRole, h: s.updateAppInstall},
		{method: "POST", path: "/api/v1/app-installs/{id}/clone", access: authed, roles: anyAccountRole, h: s.cloneAppInstall},
		{method: "POST", path: "/api/v1/app-installs/{id}/push", access: authed, roles: anyAccountRole, h: s.pushAppInstall},
		{method: "DELETE", path: "/api/v1/app-installs/{id}", access: authed, roles: anyAccountRole, h: s.removeAppInstall},
		{method: "POST", path: "/api/v1/accounts/{id}/apps", access: authed, roles: adminOrUser, h: s.createApp},
		{method: "PUT", path: "/api/v1/apps/{id}", access: authed, roles: adminOrUser, h: s.updateApp},
		{method: "DELETE", path: "/api/v1/apps/{id}", access: authed, roles: adminOrUser, h: s.deleteApp},
		{method: "POST", path: "/api/v1/apps/{id}/start", access: authed, roles: adminOrUser, h: s.appRunning(true)},
		{method: "POST", path: "/api/v1/apps/{id}/stop", access: authed, roles: adminOrUser, h: s.appRunning(false)},
		{method: "POST", path: "/api/v1/apps/{id}/restart", access: authed, roles: adminOrUser, h: s.restartApp},
		{method: "POST", path: "/api/v1/apps/{id}/install", access: authed, roles: adminOrUser, h: s.installApp},
		{method: "GET", path: "/api/v1/apps/{id}/logs", access: authed, roles: adminOrUser, h: s.appLogs},
		{method: "DELETE", path: "/api/v1/git/{id}", access: authed, roles: adminOrUser, h: s.deleteGitRepo},
		{method: "POST", path: "/api/v1/git/{id}/deploy", access: authed, roles: adminOrUser, h: s.deployGitRepo},
		{method: "POST", path: "/api/v1/git/{id}/secret", access: authed, roles: adminOrUser, h: s.newGitSecret},
		{method: "POST", path: "/api/v1/hooks/git/{id}", access: public, h: s.gitWebhook},
		{method: "POST", path: "/api/v1/accounts/{id}/tools/run", access: authed, roles: adminOrUser, h: s.runTool},
		{method: "POST", path: "/api/v1/server/terminal/unlock", access: authed, roles: adminOnly, h: s.unlockRootTerminal},
		{method: "GET", path: "/api/v1/server/terminal", access: authed, roles: adminOnly, h: s.openRootTerminal},
		{method: "POST", path: "/api/v1/accounts/{id}/cron", access: authed, roles: adminOrUser, h: s.createCronJob},
		{method: "PUT", path: "/api/v1/cron/{id}", access: authed, roles: adminOrUser, h: s.updateCronJob},
		{method: "DELETE", path: "/api/v1/cron/{id}", access: authed, roles: adminOrUser, h: s.deleteCronJob},
		{method: "GET", path: "/api/v1/accounts/{id}/ftp", access: authed, roles: adminOrUser, h: s.ftpOverview},
		{method: "POST", path: "/api/v1/accounts/{id}/ftp", access: authed, roles: adminOrUser, h: s.createFTPAccount},
		{method: "GET", path: "/api/v1/accounts/{id}/ftp/sessions", access: authed, roles: adminOrUser, h: s.ftpSessions},
		{method: "GET", path: "/api/v1/accounts/{id}/ftp/anonymous", access: authed, roles: adminOrUser, h: s.ftpAnonymous},
		{method: "PUT", path: "/api/v1/accounts/{id}/ftp/anonymous", access: authed, roles: adminOrUser, h: s.setFTPAnonymous},
		{method: "GET", path: "/api/v1/server/ftp-anonymous", access: authed, roles: adminOnly, h: s.ftpAnonymousSetting},
		{method: "PUT", path: "/api/v1/server/ftp-anonymous", access: authed, roles: adminOnly, h: s.setFTPAnonymousSetting},
		{method: "DELETE", path: "/api/v1/accounts/{id}/ftp/sessions/{pid}", access: authed, roles: adminOrUser, h: s.endFTPSession},
		{method: "PUT", path: "/api/v1/ftp/{id}", access: authed, roles: adminOrUser, h: s.updateFTPAccount},
		{method: "PUT", path: "/api/v1/ftp/{id}/password", access: authed, roles: adminOrUser, h: s.setFTPPassword},
		{method: "GET", path: "/api/v1/ftp/{id}/filezilla", access: authed, roles: adminOrUser, h: s.ftpFileZilla},
		{method: "DELETE", path: "/api/v1/ftp/{id}", access: authed, roles: adminOrUser, h: s.deleteFTPAccount},
		{method: "GET", path: "/api/v1/accounts/{id}/files", access: authed, roles: adminOrUser, h: s.listFiles},
		{method: "GET", path: "/api/v1/accounts/{id}/files/download", access: authed, roles: adminOrUser, h: s.downloadFile},
		{method: "PUT", path: "/api/v1/accounts/{id}/files/upload", access: authed, roles: adminOrUser, h: s.uploadFile},
		{method: "POST", path: "/api/v1/accounts/{id}/files/{op}", access: authed, roles: adminOrUser, h: s.fileOp},
		{method: "GET", path: "/api/v1/accounts/{id}/files/search", access: authed, roles: adminOrUser, h: s.searchFiles},
		{method: "GET", path: "/api/v1/accounts/{id}/files/trash", access: authed, roles: adminOrUser, h: s.filesTrash},
		{method: "GET", path: "/api/v1/accounts/{id}/files/usage", access: authed, roles: adminOrUser, h: s.fileUsage},
		{method: "GET", path: "/api/v1/accounts/{id}/files/text", access: authed, roles: adminOrUser, h: s.readFileText},
		{method: "PUT", path: "/api/v1/accounts/{id}/files/text", access: authed, roles: adminOrUser, h: s.writeFileText},
		{method: "GET", path: "/api/v1/jobs/{id}", access: authed, roles: anyAccountRole, h: s.getJob},
		{method: "GET", path: "/api/v1/server/php-versions", access: authed, roles: adminOrReseller, h: s.listPHPVersions},
		{method: "GET", path: "/api/v1/server/root/keys", access: authed, roles: adminOnly, h: s.listRootKeys},
		{method: "POST", path: "/api/v1/server/root/keys", access: authed, roles: adminOnly, h: s.addRootKey},
		{method: "POST", path: "/api/v1/server/root/keys/remove", access: authed, roles: adminOnly, h: s.removeRootKey},
		{method: "PUT", path: "/api/v1/server/root/password", access: authed, roles: adminOnly, h: s.setRootPassword},
		{method: "GET", path: "/api/v1/server/web", access: authed, roles: adminOnly, h: s.getWeb},
		{method: "PUT", path: "/api/v1/server/web", access: authed, roles: adminOnly, h: s.putWeb},
		{method: "GET", path: "/api/v1/server/web/status", access: authed, roles: adminOnly, h: s.getWebStatus},
		{method: "GET", path: "/api/v1/server/web/front", access: authed, roles: adminOnly, h: s.getWebFront},
		{method: "GET", path: "/api/v1/dns/zones/{id}/dnssec", access: authed, h: s.getDNSSEC},
		{method: "GET", path: "/api/v1/server/postgresql", access: authed, roles: adminOnly, h: s.getPostgreSQL},
		{method: "PUT", path: "/api/v1/server/postgresql", access: authed, roles: adminOnly, h: s.putPostgreSQL},
		{method: "PUT", path: "/api/v1/dns/zones/{id}/dnssec", access: authed, h: s.putDNSSEC},
		{method: "PUT", path: "/api/v1/server/web/front", access: authed, roles: adminOnly, h: s.putWebFront},
		{method: "GET", path: "/api/v1/server/schedules", access: authed, roles: adminOnly, h: s.getSchedules},
		{method: "PUT", path: "/api/v1/server/schedules/{kind}", access: authed, roles: adminOnly, h: s.putSchedule},
		{method: "GET", path: "/api/v1/server/web/include", access: authed, roles: adminOnly, h: s.getGlobalInclude},
		{method: "PUT", path: "/api/v1/server/web/include", access: authed, roles: adminOnly, h: s.putGlobalInclude},
		{method: "GET", path: "/api/v1/accounts/{id}/web-include", access: authed, roles: adminOnly, h: s.getInclude(store.IncludeAccount)},
		{method: "PUT", path: "/api/v1/accounts/{id}/web-include", access: authed, roles: adminOnly, h: s.putInclude(store.IncludeAccount)},
		{method: "GET", path: "/api/v1/domains/{id}/web-include", access: authed, roles: adminOnly, h: s.getInclude(store.IncludeDomain)},
		{method: "PUT", path: "/api/v1/domains/{id}/web-include", access: authed, roles: adminOnly, h: s.putInclude(store.IncludeDomain)},
		{method: "GET", path: "/api/v1/server/logs/rotation", access: authed, roles: adminOnly, h: s.getLogRotation},
		{method: "PUT", path: "/api/v1/server/logs/rotation", access: authed, roles: adminOnly, h: s.putLogRotation},
		{method: "GET", path: "/api/v1/server/resolvers", access: authed, roles: adminOnly, h: s.getResolvers},
		{method: "PUT", path: "/api/v1/server/resolvers", access: authed, roles: adminOnly, h: s.putResolvers},
		{method: "GET", path: "/api/v1/server/time", access: authed, roles: adminOnly, h: s.getTimeSync},
		{method: "PUT", path: "/api/v1/server/time", access: authed, roles: adminOnly, h: s.putTimeSync},
		{method: "GET", path: "/api/v1/server/php", access: authed, roles: adminOnly, h: s.getPHP},
		{method: "POST", path: "/api/v1/server/php/{version}", access: authed, roles: adminOnly, h: s.installPHP},
		{method: "DELETE", path: "/api/v1/server/php/{version}", access: authed, roles: adminOnly, h: s.removePHP},
		{method: "GET", path: "/api/v1/server/php/{version}/ini", access: authed, roles: adminOnly, h: s.getPHPIni},
		{method: "PUT", path: "/api/v1/server/php/{version}/ini", access: authed, roles: adminOnly, h: s.putPHPIni},
	}
	for _, rt := range s.routes {
		s.mux.Handle(rt.method+" "+rt.path, s.wrap(rt))
	}
	s.mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, r, errNotFound, s.Log)
	}))
	if s.Calendar != nil { // basic sign-in with the mailbox, no cookie: outside the API's rules too (ADR-0111)
		s.mux.Handle(calendar.Prefix, s.Calendar)
	}
	if s.WebDisk != nil { // WebDAV has its own sign-in (basic) and no cookies, so it is outside the API's rules (ADR-0110)
		s.mux.Handle(webdisk.Prefix, s.WebDisk)
	}
	if s.Plugins != nil { // pages of plugins are sent by token, without cookies, in a sandbox (ADR-0115)
		s.mux.Handle(plugins.UIPrefix, s.Plugins)
	}
	s.mux.HandleFunc(NicUpdatePath, s.nicUpdate) // dyndns2 routers: plain words, the token in Basic (ADR-0239)
	s.mux.Handle("/", s.spa())
	return s
}

type ctxKey int

const (
	keyRequestID ctxKey = iota
	keyPrincipal
	keyToken
)

func requestID(r *http.Request) string {
	id, _ := r.Context().Value(keyRequestID).(string)
	return id
}

func principal(r *http.Request) *auth.Principal {
	p, _ := r.Context().Value(keyPrincipal).(*auth.Principal)
	return p
}

func sessionToken(r *http.Request) string {
	t, _ := r.Context().Value(keyToken).(string)
	return t
}

// client describes the caller for audit and rate limits. RemoteAddr is the
// visitor's own address: behind the web server, Front puts it there.
func client(r *http.Request) auth.Client {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return auth.Client{IP: host, UserAgent: r.UserAgent(), RequestID: requestID(r)}
}

// ServeHTTP applies the global middleware, then routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rid := ids.New()
	r = r.WithContext(context.WithValue(r.Context(), keyRequestID, rid))
	sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
	s.securityHeaders(sw, r)
	sw.Header().Set("X-Request-ID", rid)

	defer func() {
		if v := recover(); v != nil {
			s.Log.Error("panic in handler", "request_id", rid, "panic", v, "stack", string(debug.Stack()))
			if !sw.wrote {
				writeProblem(sw, r, newAPIError(http.StatusInternalServerError, "internal", "internal error"), s.Log)
			}
		}
		s.Log.Info("http request", "request_id", rid, "method", r.Method, "path", r.URL.Path,
			"status", sw.status, "duration", time.Since(start), "ip", client(r).IP)
	}()
	s.mux.ServeHTTP(sw, r)
}

func (s *Server) securityHeaders(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", cspPolicy(""))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	if s.SecureCookies {
		h.Set("Strict-Transport-Security", "max-age=31536000")
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h.Set("Cache-Control", "no-store")
	}
}

func isSafeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// wrap enforces the route's access rules, then runs the handler.
func (s *Server) wrap(rt route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r, err := s.guard(r, rt)
		if err == nil {
			err = s.throttle(r)
		}
		if err == nil {
			err = rt.h(w, r)
		}
		if err != nil {
			writeProblem(w, r, err, s.Log)
		}
	})
}

func (s *Server) guard(r *http.Request, rt route) (*http.Request, error) {
	unsafe := !isSafeMethod(r.Method)
	if bearer, ok := bearerToken(r); ok && rt.access == authed {
		return s.guardToken(r, rt, bearer, unsafe)
	}
	if unsafe && !sameOrigin(r) && (rt.access != public || !rt.crossSite) {
		return r, errCrossOrigin
	}
	if rt.access == public {
		return r, nil
	}
	c, err := r.Cookie(s.cookieName)
	if err != nil || c.Value == "" {
		return r, auth.ErrUnauthenticated
	}
	token := c.Value
	if unsafe && !auth.CheckCSRF(token, r.Header.Get("X-CSRF-Token")) {
		return r, errCSRF
	}
	ctx := context.WithValue(r.Context(), keyToken, token)
	if rt.access == authed {
		p, err := s.Auth.Authenticate(ctx, token)
		if err != nil {
			return r, err
		}
		if p, err = authorizeRole(p, rt); err != nil {
			return r, err
		}
		if err := s.demoGuard(ctx, p, rt, unsafe); err != nil {
			return r, err
		}
		if p.Login.MustChangePassword && !rt.allowMustChange {
			return r, errMustChangePwd
		}
		if !rt.allowMustChange && s.Auth.MFAEnrollmentRequired(p.Login) {
			return r, errMFARequired
		}
		// Someone helping a customer cannot change the customer's sign-in.
		if p.Session.ImpersonatorID != "" && unsafe && strings.HasPrefix(rt.path, "/api/v1/me/") {
			return r, errImpersonating
		}
		ctx = context.WithValue(ctx, keyPrincipal, p)
	}
	return r.WithContext(ctx), nil
}

// bearerToken returns the API token of an Authorization header.
func bearerToken(r *http.Request) (string, bool) {
	h := r.Header.Get("Authorization")
	if len(h) > 7 && strings.EqualFold(h[:7], "Bearer ") {
		return strings.TrimSpace(h[7:]), true
	}
	return "", false
}

// guardToken authenticates a request that carries an API token (ADR-0021).
// Tokens need no CSRF token (they are not sent by browsers on their own),
// but they cannot use the pages meant for a person with a session: the
// account's security pages and everything that confirms a password.
func (s *Server) guardToken(r *http.Request, rt route, token string, unsafe bool) (*http.Request, error) {
	tp, err := s.Auth.AuthenticateToken(r.Context(), token, client(r).IP)
	if err != nil {
		return r, err
	}
	p, err := authorizeRole(tp.Principal, rt)
	if err != nil {
		return r, err
	}
	if err := s.demoGuard(r.Context(), p, rt, unsafe); err != nil {
		return r, err
	}
	switch {
	case unsafe && tp.Scope != store.TokenWrite:
		return r, errTokenReadOnly
	case !isTokenSafeRoute(rt):
		return r, errTokenForbidden
	case p.Login.MustChangePassword || s.Auth.MFAEnrollmentRequired(p.Login):
		return r, errMFARequired
	}
	return r.WithContext(context.WithValue(r.Context(), keyPrincipal, p)), nil
}

// isTokenSafeRoute reports whether a route may be used with a token: not
// the sign-in, security and session pages, which are for a person.
func isTokenSafeRoute(rt route) bool {
	return rt.path == "/api/v1/me" || !strings.HasPrefix(rt.path, "/api/v1/me/") && !strings.HasPrefix(rt.path, "/api/v1/auth/")
}

// sameOrigin refuses state-changing requests that a browser marks as
// coming from another site. Non-browser clients send neither header.
func sameOrigin(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" || site == "same-site" {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || u.Host != r.Host {
			return false
		}
	}
	return true
}

// setSessionCookie: Secure is false only in plain-HTTP local development (api.insecure_dev_http).
func (s *Server) setSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure depends on dev mode, see above
		Name: s.cookieName, Value: token, Path: "/",
		HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{ //nolint:gosec // G124: Secure depends on dev mode
		Name: s.cookieName, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: s.SecureCookies, SameSite: http.SameSiteLaxMode,
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status, w.wrote = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController and WebSocket upgrades reach the
// connection.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) Write(b []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(b)
}
