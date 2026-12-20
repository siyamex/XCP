# ADR-0162: The mail queues of nodes on the queue page

- Status: accepted
- Date: 2026-12-20
- Feature: multi-server, a "not done" item of ADR-0160

With mail on nodes, mail that waits sits in the node's Postfix queue, which the admin's queue page did not show. Now `GET /server/mail/queue` lists this
server's queue and the queue of every node that answers (a node that does not is left out of that answer); each message of a node carries `node` and
`node_name`. A server with no mail server of its own (`--no-mail`) but with nodes shows the nodes' queues instead of an error. The actions (flush, flush
all, delete, delete all) take an optional `node` and go to that node's agent; an unknown node is refused, and the audit records the node. The page has a
server picker once a node has mail waiting; the table and the actions apply to the server picked.

Verified by unit tests (the queues of this server and a node, marked; an action to a node; an unknown node refused) and `tsc`. Not tried against a real
node's queue.
