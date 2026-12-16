# ADR-0148: The file manager and Web Disk for accounts on nodes

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), a "not done" item of ADR-0119

## Decision

The file manager talks to an account's file helper (xcp-userd, running as the account) over a Unix socket on the same machine. For an account on a node the helper is
on the node, so the controller now sends the same HTTP requests **through the node's agent**:

- a new bidirectional gRPC call, `UserHelperTunnel`: the first message names the account and carries the method, path and query; the following ones are the
  request body (64 KiB chunks); the first reply is the status and a few headers (`Content-Type`, `Content-Length`, `Content-Disposition`, `X-Entry-Name`,
  `Last-Modified`); the following ones are the body; closing the stream ends it. Uploads and downloads are streamed, not held in memory.
- the node's agent starts the account's helper if needed and makes the request to its socket. It accepts only GET, POST, PUT and DELETE, a path that starts with one
  slash and has no `?`, `#`, spaces or line breaks, and a bounded query. Only the helper's socket of an account of this panel can be reached, never another file.
- on the controller `userfs.Client` gets a `RoundTripper` (`agentrpc.TunnelTransport`) that does this; the files service uses it for accounts with a node and names the
  node in the context, so the router sends the stream there. Nothing in the file manager's API or page changed; Web Disk (WebDAV) uses the same service and works for
  node accounts too, so its refusal is gone.
- the agent's local server now also has a stream interceptor (peer UID check and a log line), as the unary calls always had.

## Not done

- The terminal of an account on a node still needs this server (its socket carries a live shell, a different shape from one request and answer).
- Tested with a real gRPC stream between a client and a server and a real helper on a Unix socket (bodies of 480 KB each way, headers, the helper's errors with their
  status and code, a bad method or path refused), and through the service with an in-process stand-in for the node. **Not tried across a real machine boundary** with mTLS, and
  not in `nodes.sh`.
- A request is one stream; the HTTP transport keeps nothing open between requests, so each call costs a stream setup (fine for a file manager, not tuned).
