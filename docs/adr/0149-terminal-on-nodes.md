# ADR-0149: The web terminal for accounts on nodes

- Status: accepted
- Date: 2026-12-16
- Feature: multi-server (01-architecture.md §7), after ADR-0148

## Decision

The terminal's WebSocket to an account's terminal helper (`xcp-userd --terminal`) now also goes through the node's agent, using the tunnel of ADR-0148:

- the tunnel's first message may carry the headers of a WebSocket upgrade (`Upgrade`, `Connection`, `Sec-WebSocket-Key`, `-Version`, `-Protocol`, `-Extensions`, and no
  other request header); the path `/v1/terminal` is the one that means the terminal helper (the agent starts `xcp-term@<user>` and uses its socket), any other path the file helper;
- when the helper answers 101 the stream becomes the connection itself, both ways, until either side closes; the controller side hands the WebSocket library a body it can
  read and write (an `http.RoundTripper` that returns an `io.ReadWriteCloser` for a 101), so `internal/term`'s proxy, the 30-minute idle limit, the session checks and the audit
  records are unchanged. The audit record now also names the node.
- the "not on a node" refusal of the terminal is gone.

## Not done

- Tested with a real gRPC stream and a real WebSocket helper stand-in over a Unix socket (a hello, echoes of 7 bytes and of 200 KB, a text message that stays text),
  **not with the real `xcp-userd` terminal, a real shell or across machines**, and not in `nodes.sh`. There is no unit test of `terminal.Service.Open` for a node account
  (the in-process fake cannot upgrade a connection).
- The root terminal (the admin's shell on the controller itself) is not about accounts and is unchanged.
