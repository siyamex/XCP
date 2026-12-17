package install

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"
)

// A node (ADR-0119) is a server set up for another panel to manage: it runs the agent, and the servers its accounts need, and listens for
// that panel's agent calls over mutual TLS. It has no panel of its own.
const (
	NodeDir       = "/etc/xcp/node"
	NodeCA        = NodeDir + "/ca.pem"
	NodeCert      = NodeDir + "/tls.pem"
	NodeKey       = NodeDir + "/tls.key"
	nodeSection   = "[agent.node]"
	defaultListen = ":2444"
)

type nodeBundle struct {
	CA     string `json:"ca"`
	Cert   string `json:"cert"`
	Key    string `json:"key"`
	Listen string `json:"listen"`
	// Connect makes the node dial the panel (a node behind NAT): the agent does not listen then.
	Connect string `json:"connect"`
}

// nodeSetup puts the panel's bundle on the node and makes the agent listen with it. Without a bundle, a node that has one keeps it.
func (in *installer) nodeSetup() error {
	if in.o.DryRun {
		in.logf("    would put the node bundle in %s and make the agent listen for its panel", NodeDir)
		return nil
	}
	have := false
	if _, err := os.Stat(in.path(NodeCert)); err == nil {
		have = true
	}
	listen, connect := defaultListen, ""
	if in.o.NodeBundle == "" {
		if !have {
			return errors.New("--node needs --node-bundle: the file the panel made when the node was added")
		}
	} else {
		raw, err := os.ReadFile(in.o.NodeBundle)
		if err != nil {
			return err
		}
		var b nodeBundle
		if err := json.Unmarshal(raw, &b); err != nil || b.CA == "" || b.Cert == "" || b.Key == "" {
			return errors.New("--node-bundle is not a bundle from the panel (ca, cert and key are needed)")
		}
		if b.Listen != "" {
			listen = b.Listen
		}
		connect = b.Connect
		if err := in.makeDirs([]dirSpec{{NodeDir, 0o750, rootRoot}}); err != nil {
			return err
		}
		changed := false
		for _, f := range []struct {
			path, content string
			mode          os.FileMode
		}{{NodeCA, b.CA, 0o644}, {NodeCert, b.Cert, 0o644}, {NodeKey, b.Key, 0o600}} {
			w, err := in.writeFile(f.path, []byte(f.content), f.mode, rootRoot, false)
			if err != nil {
				return err
			}
			changed = changed || w
		}
		if changed {
			in.restart = true // the agent must load the new certificate
		}
	}
	cur, err := os.ReadFile(in.path(ConfigFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if strings.Contains(string(cur), nodeSection) {
		return nil
	}
	section := "\n" + nodeSection + "\n" + nodeEndpoint(listen, connect) + "cert = \"" + NodeCert + "\"\nkey = \"" + NodeKey + "\"\nclient_ca = \"" + NodeCA + "\"\n"
	if _, err := in.writeFile(ConfigFile, append(cur, []byte(section)...), 0o644, rootRoot, false); err != nil {
		return err
	}
	in.restart = true
	return nil
}

// nodeServices starts the agent and what it needs; the panel's own services are left stopped.
func (in *installer) nodeServices(ctx context.Context) error {
	sys := in.o.Sys
	if in.o.DryRun {
		in.logf("    would run: systemctl daemon-reload; systemctl enable --now xcp-agent xcp-logd xcp-firewall")
		return nil
	}
	if in.reload {
		if err := sys.Systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if err := sys.Systemctl(ctx, "enable", "--now", "xcp-agent.service", "xcp-logd.service", "xcp-firewall.service"); err != nil {
		return err
	}
	if in.restart {
		in.logf("    restarting services (binaries, units or the bundle changed)")
		return sys.Systemctl(ctx, "restart", "xcp-agent.service", "xcp-logd.service")
	}
	return nil
}

// nodeEndpoint is the line of the agent's config that says how the panel and the node meet: the node listens, or (behind NAT) it dials the panel.
func nodeEndpoint(listen, connect string) string {
	if connect != "" {
		return "connect = \"" + connect + "\"\n"
	}
	return "listen = \"" + listen + "\"\n"
}
