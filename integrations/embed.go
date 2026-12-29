// Package integrations holds the modules for billing systems, so the panel can hand them out (ADR-0246).
package integrations

import "embed"

// FS has one folder per billing system.
//
//go:embed whmcs fossbilling
var FS embed.FS
