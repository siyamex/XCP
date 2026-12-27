// Package plans manages packages (hosting plans) and feature lists
// (ADM-PKG-01/02). A package sets an account's limits; its feature list
// decides which panel features the account may use at all.
package plans

import "slices"

// Feature is a switchable part of the user panel. The UI shows a translated
// label from the key ("features.<key>"), grouped by Group.
type Feature struct {
	Key   string `json:"key"`
	Group string `json:"group"`
}

// Catalog lists every feature, in display order. Adding a feature here makes
// it available to feature lists; code that offers the feature must check
// the account's list (02-tech-stack-and-repo.md §4, "Feature flags").
var Catalog = []Feature{
	{"domains", "domains"},
	{"redirects", "domains"},
	{"dns_editor", "domains"},
	{"ssl", "domains"},
	{"email", "email"},
	{"webmail", "email"},
	{"spam_filter", "email"},
	{"calendar", "email"},      // calendars and contacts of its mailboxes over CalDAV and CardDAV (USR-MAIL-13)
	{"mailing_lists", "email"}, // Mailman lists on its domains (USR-MAIL-14)
	{"mysql", "databases"},
	{"postgresql", "databases"},
	{"redis", "databases"}, // a Redis of the account's own (USR-DB-09)
	{"phpmyadmin", "databases"},
	{"file_manager", "files"},
	{"ftp", "files"},
	{"webdisk", "files"}, // WebDAV logins to a folder of the home, to open it like a disk (USR-FILE-07)
	{"backups", "files"},
	{"backup_remote", "files"}, // its own remote backup destinations and schedule (USR-BAK-04)
	{"php_settings", "web"},
	{"error_pages", "web"},
	{"hotlink_protection", "web"},
	{"waf", "web"},            // the web application firewall of its domains (USR-WEB-10)
	{"web_directives", "web"}, // its own Apache directives for a domain, from a short list (USR-DOM-10)
	{"php_extensions", "web"}, // turn PHP extensions on or off, from the admin's list (USR-WEB-03)
	{"ip_blocker", "web"},
	{"cron", "advanced"},
	{"ssh", "advanced"},
	{"terminal", "advanced"},
	{"git", "advanced"},
	{"apps", "advanced"},
	{"containers", "advanced"},      // container apps, run by rootless Podman as the account (USR-APP-08)
	{"malware_scanner", "advanced"}, // scan its own files (USR-ADV-04)
	{"compilers", "advanced"},       // may run the compilers when the server restricts them (ADM-SEC-09)
	{"stats", "stats"},
	{"logs", "stats"},
	{"uptime", "stats"}, // watch a page of its domains and get mail when it stops answering (USR-STAT-06)
}

// IsFeature reports whether key is in the catalog.
func IsFeature(key string) bool {
	return slices.ContainsFunc(Catalog, func(f Feature) bool { return f.Key == key })
}

// AllFeatures returns every feature key.
func AllFeatures() []string {
	out := make([]string, len(Catalog))
	for i, f := range Catalog {
		out[i] = f.Key
	}
	return out
}
