package nodes

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/siyamex/XCP/internal/store"
)

// Where an agent call goes. Every RPC of the agent is classified (TestEveryAgentCallIsClassified): a call about an account goes to the
// account's node, a call about this server goes to this server. A call that is neither fails: never to this server by default, because that
// would make the account's user, home and pool here for an account that lives elsewhere.
//
//   - A request with a string field "username" is about that account.
//   - accountKeyed lists the calls that name accounts in other fields.
//   - controllerOnly lists the calls about this server itself.
var accountKeyed = map[string][]string{
	"AccountRename":     {"old_username", "new_username"},
	"BackupRenameFiles": {"old_username", "new_username"},
	"AccountTreeCopy":   {"from_username", "to_username"},
}

// controllerOnly is the agent's server-wide calls: the web server's and the mail server's settings, DNS zones, the firewall, MariaDB's own
// settings, the host's time, resolvers and updates, services, the import folder, hooks. They act on the server the panel runs on.
var controllerOnly = map[string]bool{
	"NodeCertInstall": true,
	"ApacheStatus":    true, "AppRuntimes": true, "BackupCreateSystem": true, "BackupRemoteTest": true, "ClamAVStatus": true,
	"CompilerAccessSet": true, "ConfigOverrideGet": true, "ConfigOverrideList": true, "ConfigOverrideSet": true, "DNSSECKeys": true,
	"DNSZoneApply": true, "DNSZoneDelete": true, "DNSZoneList": true, "FTPSessionKill": true, "FTPSessions": true,
	"FileRemoveManaged": true, "FileWriteManaged": true, "FirewallApply": true, "HookList": true, "HookRun": true,
	"HostCertificateInstall": true, "HostnameSet": true, "ImportDelete": true, "ImportFetch": true, "ImportFiles": true,
	"ImportInspect": true, "ImportUploadAbort": true, "ImportUploadFinish": true, "ImportUploadWrite": true, "LogRotationSet": true,
	"MailFiltersCheck": true, "MailQueueAction": true, "MailQueueList": true, "MailSettingsApply": true, "MailWebmailExpire": true,
	"MySQLInventory": true, "MySQLKill": true, "MySQLListen": true, "MySQLOrphanDrop": true, "MySQLProcesses": true,
	"MySQLRootPassword": true, "MySQLServerTest": true, "MySQLServersApply": true, "MySQLSignonExpire": true, "MySQLSlowLog": true,
	"MySQLStatus": true, "MySQLTuningSet": true, "MySQLUpgradeBackup": true, "MySQLUpgradePlan": true, "MySQLUpgradeRun": true,
	"MySQLVariables": true, "OSUpdatesSet": true, "PGSetEnabled": true, "PGStatus": true, "PHPExtensionList": true,
	"PHPGlobalIniGet": true, "PHPGlobalIniSet": true, "PHPInstall": true, "PHPRemove": true, "PHPVersions": true, "Ping": true, "ResolversGet": true,
	"ResolversSet": true, "ResourceSample": true, "RootKeyAdd": true, "RootKeyRemove": true, "RootKeysList": true,
	"RootPasswordSet": true, "SSHSettingsSet": true, "SecurityState": true, "ServerReboot": true, "ServerStatus": true,
	"ServiceAction": true, "ServiceLog": true, "ServiceStatus": true, "TimeSyncGet": true, "TimeSyncSet": true,
	"TimezoneSet": true, "UserDirSet": true, "WAFLog": true, "WAFStatus": true, "WebFrontGet": true,
	"WebFrontSet": true, "WebGlobalSet": true, "WebIncludeSet": true, "WebLogList": true, "WebLogRead": true,
	"ListArchiveIndex": true, "ListArchiveMessage": true, "MailLogRead": true,
}

// kind is how a method is routed.
type kind int

const (
	kindUnknown kind = iota
	kindController
	kindAccount // by the fields in fields
)

type route struct {
	kind   kind
	fields []protoreflect.Name
}

// routes is built from the agent's service descriptor: every method, how it is routed.
var routes = buildRoutes()

func buildRoutes() map[string]route {
	d, err := protoregistry.GlobalFiles.FindDescriptorByName("xcp.agent.v1.AgentService")
	if err != nil {
		panic(err)
	}
	svc := d.(protoreflect.ServiceDescriptor)
	out := map[string]route{}
	for i := 0; i < svc.Methods().Len(); i++ {
		m := svc.Methods().Get(i)
		name := string(m.Name())
		full := "/" + string(svc.FullName()) + "/" + name
		if f := m.Input().Fields().ByName("username"); f != nil && f.Kind() == protoreflect.StringKind {
			out[full] = route{kind: kindAccount, fields: []protoreflect.Name{"username"}}
			continue
		}
		if fs, ok := accountKeyed[name]; ok {
			r := route{kind: kindAccount}
			for _, f := range fs {
				r.fields = append(r.fields, protoreflect.Name(f))
			}
			out[full] = r
			continue
		}
		if controllerOnly[name] {
			out[full] = route{kind: kindController}
		}
	}
	return out
}

// Unclassified lists the agent calls the router does not know how to route (the test wants none).
func Unclassified() []string {
	d, _ := protoregistry.GlobalFiles.FindDescriptorByName("xcp.agent.v1.AgentService")
	svc := d.(protoreflect.ServiceDescriptor)
	var out []string
	for i := 0; i < svc.Methods().Len(); i++ {
		m := svc.Methods().Get(i)
		if _, ok := routes["/"+string(svc.FullName())+"/"+string(m.Name())]; !ok {
			out = append(out, string(m.Name()))
		}
	}
	return out
}

// Stale lists the entries of the tables above that name no agent call, or one that carries a username (and so is routed by it): they are mistakes.
func Stale() []string {
	d, _ := protoregistry.GlobalFiles.FindDescriptorByName("xcp.agent.v1.AgentService")
	svc := d.(protoreflect.ServiceDescriptor)
	var out []string
	check := func(name string) {
		m := svc.Methods().ByName(protoreflect.Name(name))
		if m == nil {
			out = append(out, name+" (no such call)")
		} else if f := m.Input().Fields().ByName("username"); f != nil {
			out = append(out, name+" (has a username)")
		}
	}
	for n := range controllerOnly {
		check(n)
	}
	for n := range accountKeyed {
		m := svc.Methods().ByName(protoreflect.Name(n))
		if m == nil {
			out = append(out, n+" (no such call)")
			continue
		}
		for _, f := range accountKeyed[n] {
			if m.Input().Fields().ByName(protoreflect.Name(f)) == nil {
				out = append(out, n+" (no field "+f+")")
			}
		}
	}
	return out
}

// ErrNodeDown is returned for a call to a node that cannot be reached.
var ErrNodeDown = errors.New("the node does not answer")

// Router is a grpc.ClientConnInterface that sends each agent call to the right server. With no nodes it is this server's connection and nothing else.
type Router struct {
	// Local is the connection to this server's agent.
	Local grpc.ClientConnInterface
	// Active tells whether there are nodes at all; when not, every call goes to Local without a look.
	Active func(ctx context.Context) bool
	// NodeOf is the node an account lives on ("" for this server); ok is false when there is no such account.
	NodeOf func(ctx context.Context, username string) (node string, ok bool, err error)
	// Conn is the connection to a node.
	Conn func(ctx context.Context, node string) (grpc.ClientConnInterface, error)

	mu    sync.Mutex
	cache map[string]cached
	Now   func() time.Time
}

type cached struct {
	node string
	at   time.Time
}

const cacheTTL = 5 * time.Second

func (r *Router) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// nodeOf is the node of an account; known is false for a name that is no account.
func (r *Router) nodeOf(ctx context.Context, user string) (node string, known bool, err error) {
	r.mu.Lock()
	if c, ok := r.cache[user]; ok && r.now().Sub(c.at) < cacheTTL {
		r.mu.Unlock()
		return c.node, true, nil
	}
	r.mu.Unlock()
	node, ok, err := r.NodeOf(ctx, user)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	r.mu.Lock()
	if r.cache == nil || len(r.cache) > 20000 {
		r.cache = map[string]cached{}
	}
	r.cache[user] = cached{node, r.now()}
	r.mu.Unlock()
	return node, true, nil
}

// Forget drops what the router remembers of an account's node (it was made, renamed or removed).
func (r *Router) Forget(user string) {
	r.mu.Lock()
	delete(r.cache, user)
	r.mu.Unlock()
}

// target is the node a call goes to, "" for this server.
func (r *Router) target(ctx context.Context, method string, args any) (string, error) {
	if id, ok := ctxNode(ctx); ok {
		return id, nil // a job that knows where it is going
	}
	if !r.Active(ctx) {
		return "", nil
	}
	rt, ok := routes[method]
	if !ok {
		return "", status.Errorf(codes.Unimplemented, "agent call %s is not known to the node router", method)
	}
	if rt.kind == kindController {
		return "", nil
	}
	msg, ok := args.(proto.Message)
	if !ok {
		return "", status.Errorf(codes.Internal, "agent call %s: a request that is not a message", method)
	}
	var node string
	seen := false
	for _, f := range rt.fields {
		fd := msg.ProtoReflect().Descriptor().Fields().ByName(f)
		if fd == nil {
			return "", status.Errorf(codes.Internal, "agent call %s: no field %s", method, f)
		}
		user := msg.ProtoReflect().Get(fd).String()
		if user == "" {
			continue
		}
		n, known, err := r.nodeOf(ctx, user)
		if err != nil {
			return "", err
		}
		if !known {
			if len(rt.fields) > 1 {
				continue // a rename: one of the two names is not an account (yet, or any more)
			}
			return "", status.Errorf(codes.FailedPrecondition, "an agent call names the account %q, which the panel does not know: not sent anywhere", user)
		}
		if seen && n != node {
			return "", status.Errorf(codes.FailedPrecondition, "agent call %s is about accounts on different servers: not supported", method)
		}
		node, seen = n, true
	}
	if !seen {
		return "", status.Errorf(codes.FailedPrecondition, "agent call %s names no account the panel knows: not sent anywhere", method)
	}
	return node, nil
}

func (r *Router) conn(ctx context.Context, node string) (grpc.ClientConnInterface, error) {
	if node == "" {
		return r.Local, nil
	}
	c, err := r.Conn(ctx, node)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "node %s: %v", node, err)
	}
	return c, nil
}

// Invoke implements grpc.ClientConnInterface.
func (r *Router) Invoke(ctx context.Context, method string, args, reply any, opts ...grpc.CallOption) error {
	node, err := r.target(ctx, method, args)
	if err != nil {
		return err
	}
	c, err := r.conn(ctx, node)
	if err != nil {
		return err
	}
	return c.Invoke(ctx, method, args, reply, opts...)
}

// NewStream implements grpc.ClientConnInterface. A stream has no request to read the account from: it goes where the context says, else
// here, and only a call about the server itself may go here.
func (r *Router) NewStream(ctx context.Context, desc *grpc.StreamDesc, method string, opts ...grpc.CallOption) (grpc.ClientStream, error) {
	node := ""
	if id, ok := ctxNode(ctx); ok {
		node = id
	} else if r.Active(ctx) {
		if rt, ok := routes[method]; !ok || rt.kind != kindController {
			return nil, status.Errorf(codes.Unimplemented, "agent stream %s needs a node chosen by the caller", method)
		}
	}
	c, err := r.conn(ctx, node)
	if err != nil {
		return nil, err
	}
	return c.NewStream(ctx, desc, method, opts...)
}

// WithNode makes the agent calls made with the returned context go to the node (and "" to this server), whatever they name.
func WithNode(ctx context.Context, node string) context.Context { return store.WithNode(ctx, node) }

func ctxNode(ctx context.Context) (string, bool) { return store.NodeFrom(ctx) }

// String describes the routes, for a log line at start.
func (r *Router) String() string {
	var accountCalls, serverCalls int
	for _, rt := range routes {
		if rt.kind == kindAccount {
			accountCalls++
		} else {
			serverCalls++
		}
	}
	return fmt.Sprintf("%d account calls, %d server calls", accountCalls, serverCalls)
}
