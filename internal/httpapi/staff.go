package httpapi

import (
	"slices"
	"strings"
)

// Staff (ADM-RSL-07, ADR-0089). A staff login is an admin that may use only
// some areas of the admin's panel: the support desk, DNS, mail, the database
// server and the read-only monitoring pages. The router decides, for every
// request, whether the route is in one of its areas; **a route that is in no
// area is closed to it**, so a new admin route is closed to staff until it is
// added here on purpose. The services see a normal admin, so they need no
// knowledge of staff.

// Staff areas.
const (
	StaffAccounts   = "accounts"   // the support desk: customers, packages to choose from, suspend, passwords, sign-in
	StaffDNS        = "dns"        // zones and the server's DNS
	StaffMail       = "mail"       // the mail server's queue, deliveries, holds, statistics, troubleshooter
	StaffDatabases  = "databases"  // MariaDB connections, slow queries, the database map
	StaffMonitoring = "monitoring" // status, metrics, services, jobs and the audit log: reading only
	// Billing, per action (ADR-0208): the desk that raises and records invoices, giving money back, and setting the store up.
	StaffBilling        = "billing"          // orders, invoices, subscriptions and reports: read; raise, cancel and mark invoices paid
	StaffBillingRefunds = "billing_refunds"  // refunds, account credit and affiliate payouts: money going out
	StaffBillingStore   = "billing_settings" // prices, add-ons, coupons, domain prices, subscriptions' dates and the store's settings
	StaffTickets        = "tickets"          // the support tickets the admin answers, its departments and canned replies (ADR-0213)
)

// StaffAreaList is every area, in the order the page shows them.
var StaffAreaList = []string{StaffAccounts, StaffDNS, StaffMail, StaffDatabases, StaffMonitoring, StaffBilling, StaffBillingRefunds, StaffBillingStore, StaffTickets}

// staffRoutes are the routes of a single method and path in an area. What is
// not here and not in staffPrefixes is closed: terminating accounts,
// impersonating, moving, bulk changes, resellers, the server's settings,
// firewall, SSL, backups, the root terminal and managing staff.
var staffRoutes = map[string]string{
	"GET /api/v1/accounts":                                       StaffAccounts,
	"POST /api/v1/accounts":                                      StaffAccounts,
	"GET /api/v1/accounts/{id}":                                  StaffAccounts,
	"PUT /api/v1/accounts/{id}":                                  StaffAccounts,
	"GET /api/v1/accounts/usage":                                 StaffAccounts,
	"GET /api/v1/accounts/{id}/note":                             StaffAccounts,
	"PUT /api/v1/accounts/{id}/note":                             StaffAccounts,
	"POST /api/v1/accounts/{id}/suspend":                         StaffAccounts,
	"POST /api/v1/accounts/{id}/unsuspend":                       StaffAccounts,
	"POST /api/v1/accounts/{id}/password":                        StaffAccounts,
	"GET /api/v1/accounts/{id}/sign-in":                          StaffAccounts,
	"POST /api/v1/accounts/{id}/sign-in/require-password-change": StaffAccounts,
	"POST /api/v1/accounts/{id}/sign-in/reset-2fa":               StaffAccounts,
	"GET /api/v1/packages":                                       StaffAccounts,
	"GET /api/v1/packages/{id}":                                  StaffAccounts,
	"GET /api/v1/feature-lists":                                  StaffAccounts,
	"GET /api/v1/feature-lists/{id}":                             StaffAccounts,
	"GET /api/v1/features":                                       StaffAccounts,
	"GET /api/v1/server/php-versions":                            StaffAccounts,
	"GET /api/v1/server/status":                                  StaffMonitoring,
	"GET /api/v1/server/metrics":                                 StaffMonitoring,
	"GET /api/v1/server/resources":                               StaffMonitoring,
	"GET /api/v1/server/advisor":                                 StaffMonitoring,
	"GET /api/v1/server/services":                                StaffMonitoring,
	"GET /api/v1/server/services/restarts":                       StaffMonitoring,
	"GET /api/v1/server/services/{id}/log":                       StaffMonitoring,
	"GET /api/v1/server/jobs":                                    StaffMonitoring,
	"GET /api/v1/server/alerts":                                  StaffMonitoring,
	"GET /api/v1/server/malware":                                 StaffMonitoring,
	"GET /api/v1/server/web/status":                              StaffMonitoring,
	"GET /api/v1/server/backups":                                 StaffMonitoring,
	"GET /api/v1/server/backups/report":                          StaffMonitoring,
	"GET /api/v1/audit":                                          StaffMonitoring,
	"PUT /api/v1/accounts/{id}/mail-hold":                        StaffMail,
	"DELETE /api/v1/accounts/{id}/mail-hold":                     StaffMail,
	"GET /api/v1/server/mail/deliverability":                     StaffMail,
	"GET /api/v1/server/mail/deliveries":                         StaffMail,
	"GET /api/v1/server/mail/holds":                              StaffMail,
	"GET /api/v1/server/mail/stats":                              StaffMail,
	"GET /api/v1/server/mail/trace":                              StaffMail,
	"GET /api/v1/server/mail/queue":                              StaffMail,
	"POST /api/v1/server/mail/queue":                             StaffMail,
	"POST /api/v1/server/mail/repair-permissions":                StaffMail,
	"GET /api/v1/server/dns":                                     StaffDNS,
	"GET /api/v1/server/dns/orphans":                             StaffDNS,
	"GET /api/v1/server/dns/sync":                                StaffDNS,
	"POST /api/v1/server/dns/sync":                               StaffDNS,
	"GET /api/v1/server/mysql":                                   StaffDatabases,
	"GET /api/v1/server/mysql/processes":                         StaffDatabases,
	"POST /api/v1/server/mysql/processes/{id}/kill":              StaffDatabases,
	"GET /api/v1/server/mysql/slow-log":                          StaffDatabases,
	"GET /api/v1/server/mysql/map":                               StaffDatabases,
	"GET /api/v1/server/mysql/settings":                          StaffDatabases,
	// Billing (ADR-0208).
	"GET /api/v1/billing/summary":                                   StaffBilling,
	"GET /api/v1/billing/orders":                                    StaffBilling,
	"POST /api/v1/billing/invoices":                                 StaffBilling,
	"GET /api/v1/billing/accounts/{id}/items":                       StaffBilling,
	"POST /api/v1/billing/accounts/{id}/items":                      StaffBilling,
	"POST /api/v1/billing/accounts/{id}/items/invoice":              StaffBilling,
	"DELETE /api/v1/billing/items/{id}":                             StaffBilling,
	"GET /api/v1/billing/quotes":                                    StaffBilling,
	"GET /api/v1/billing/bundles":                                   StaffBilling,
	"POST /api/v1/billing/bundles":                                  StaffBillingStore,
	"PUT /api/v1/billing/bundles/{id}":                              StaffBillingStore,
	"DELETE /api/v1/billing/bundles/{id}":                           StaffBillingStore,
	"POST /api/v1/billing/quotes":                                   StaffBilling,
	"DELETE /api/v1/billing/quotes/{id}":                            StaffBilling,
	"POST /api/v1/billing/orders/{id}/paid":                         StaffBilling,
	"POST /api/v1/billing/orders/{id}/cancel":                       StaffBilling,
	"POST /api/v1/billing/orders/{id}/edit":                         StaffBilling,
	"POST /api/v1/billing/orders/bulk":                              StaffBilling,
	"GET /api/v1/billing/reconcile":                                 StaffBilling,
	"POST /api/v1/billing/orders/{id}/retry":                        StaffBilling,
	"POST /api/v1/billing/orders/{id}/registered":                   StaffBilling,
	"POST /api/v1/billing/orders/{id}/dispute-cleared":              StaffBilling,
	"GET /api/v1/billing/subscriptions":                             StaffBilling,
	"GET /api/v1/billing/report":                                    StaffBilling,
	"GET /api/v1/billing/invoices.csv":                              StaffBilling,
	"GET /api/v1/billing/insights":                                  StaffBilling,
	"GET /api/v1/billing/report.pdf":                                StaffBilling,
	"GET /api/v1/billing/domain-registrations":                      StaffBilling,
	"GET /api/v1/billing/domain-registrations/{domain}/nameservers": StaffBilling,
	"PUT /api/v1/billing/domain-registrations/{domain}/nameservers": StaffBilling,
	"PUT /api/v1/billing/domain-registrations/{domain}/protection":  StaffBilling,
	"POST /api/v1/billing/domain-registrations/{domain}/auth-code":  StaffBilling,
	"PUT /api/v1/billing/domain-registrations/{domain}/contact":     StaffBilling,
	"GET /api/v1/billing/orders/{id}/transfer-code":                 StaffBilling,
	"GET /api/v1/billing/accounts/{id}/addons":                      StaffBilling,
	"GET /api/v1/billing/accounts/{id}/credit":                      StaffBilling,
	"GET /api/v1/billing/accounts/{id}/profile":                     StaffBilling,
	"PUT /api/v1/billing/accounts/{id}/profile":                     StaffBilling,
	"GET /api/v1/billing/accounts/{id}/export":                      StaffBilling,
	"GET /api/v1/billing/accounts/{id}/timeline":                    StaffBilling,
	"POST /api/v1/billing/privacy/erase":                            StaffBillingStore,
	"GET /api/v1/billing/prices":                                    StaffBilling,
	"GET /api/v1/billing/addons":                                    StaffBilling,
	"GET /api/v1/billing/deliveries":                                StaffBilling,
	"GET /api/v1/billing/customer-groups":                           StaffBilling,
	"GET /api/v1/billing/downloads":                                 StaffBilling,
	"POST /api/v1/billing/downloads":                                StaffBillingStore,
	"DELETE /api/v1/billing/downloads/{id}":                         StaffBillingStore,
	"POST /api/v1/billing/customer-groups":                          StaffBillingStore,
	"PUT /api/v1/billing/customer-groups/{id}":                      StaffBillingStore,
	"DELETE /api/v1/billing/customer-groups/{id}":                   StaffBillingStore,
	"GET /api/v1/billing/customers/{id}/meta":                       StaffBilling,
	"PUT /api/v1/billing/customers/{id}/meta":                       StaffBilling,
	"GET /api/v1/billing/duplicates":                                StaffBilling,
	"POST /api/v1/billing/deliveries/{id}":                          StaffBilling,
	"GET /api/v1/billing/coupons":                                   StaffBilling,
	"GET /api/v1/billing/domain-prices":                             StaffBilling,
	"POST /api/v1/billing/orders/{id}/refund":                       StaffBillingRefunds,
	"POST /api/v1/billing/accounts/{id}/credit":                     StaffBillingRefunds,
	"GET /api/v1/billing/affiliates":                                StaffBillingRefunds,
	"POST /api/v1/billing/affiliates/{id}/payout":                   StaffBillingRefunds,
	"PUT /api/v1/billing/prices/{id}":                               StaffBillingStore,
	"POST /api/v1/billing/addons":                                   StaffBillingStore,
	"PUT /api/v1/billing/addons/{id}":                               StaffBillingStore,
	"DELETE /api/v1/billing/addons/{id}":                            StaffBillingStore,
	"PUT /api/v1/billing/coupons/{code}":                            StaffBillingStore,
	"DELETE /api/v1/billing/coupons/{code}":                         StaffBillingStore,
	"PUT /api/v1/billing/domain-prices/{tld}":                       StaffBillingStore,
	"DELETE /api/v1/billing/domain-prices/{tld}":                    StaffBillingStore,
	"GET /api/v1/billing/settings":                                  StaffBillingStore,
	"PUT /api/v1/billing/settings":                                  StaffBillingStore,
	"PUT /api/v1/billing/subscriptions/{id}":                        StaffBillingStore,
	"DELETE /api/v1/billing/subscriptions/{id}":                     StaffBillingStore,
	"GET /api/v1/billing/emails":                                    StaffBilling,
	"POST /api/v1/billing/emails/{id}/resend":                       StaffBilling,
	"GET /api/v1/billing/gateway-log":                               StaffBilling,
	"GET /api/v1/tickets":                                           StaffTickets,
	"GET /api/v1/tickets/{id}":                                      StaffTickets,
	"PATCH /api/v1/tickets/{id}":                                    StaffTickets,
	"POST /api/v1/tickets/{id}/messages":                            StaffTickets,
	"POST /api/v1/tickets/{id}/close":                               StaffTickets,
	"GET /api/v1/tickets/{id}/attachments/{file}":                   StaffTickets,
	"GET /api/v1/tickets/options":                                   StaffTickets,
	"GET /api/v1/kb":                                                StaffTickets,
	"POST /api/v1/kb":                                               StaffTickets,
	"GET /api/v1/kb/{id}":                                           StaffTickets,
	"PUT /api/v1/kb/{id}":                                           StaffTickets,
	"DELETE /api/v1/kb/{id}":                                        StaffTickets,
	"PUT /api/v1/tickets/desk":                                      StaffTickets,
	"GET /api/v1/tickets/report":                                    StaffTickets,
}

// staffPrefixes are whole families of routes (every method) in an area: the
// DNS zones and their records, which are the customers' own pages as well.
// The server's own settings (MariaDB's root password and remote access, the
// mail server's settings, DNS settings and bulk changes) are listed one by
// one above, or closed.
var staffPrefixes = []struct{ prefix, area string }{
	{"/api/v1/dns/", StaffDNS},
}

// staffBase are the routes every staff login has: its own sign-in pages,
// tokens and announcements, and the jobs it started.
func staffBase(pattern string) bool { return subUserBase(pattern) }

// StaffMay reports whether a staff login with these areas may use a route.
func StaffMay(areas []string, method, pattern string) bool {
	if staffBase(pattern) {
		return true
	}
	if a, ok := staffRoutes[method+" "+pattern]; ok {
		return slices.Contains(areas, a)
	}
	for _, p := range staffPrefixes {
		if strings.HasPrefix(pattern, p.prefix) {
			return slices.Contains(areas, p.area)
		}
	}
	return false
}
