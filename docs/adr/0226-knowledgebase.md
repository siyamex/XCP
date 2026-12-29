# ADR-0226: The knowledgebase

- Status: accepted
- Date: 2026-12-29
- Feature: M9 knowledgebase (P1)

## Context

The panel's support links pointed customers to outside pages. A host answering the same questions in
tickets had nowhere in the panel to write the answer once.

## Decision

Help articles belong to the side that answers tickets (ADR-0213): the admins (and their staff with the tickets area), or a
reseller for its customers. Each has a title, a category, plain text (blank lines between paragraphs; no HTML, so nothing to
sanitise), an order within its category, a published switch (a draft is seen only by its writers) and, for the admins'
articles, a public switch. At most 500 per side, 20 000 characters each; views are counted.

- `GET /kb?q=` and `GET /kb/{id}`: a customer reads its answering side's published articles; a reseller the admins' and its own;
  the answering side its drafts too. `q` matches the title or the text.
- `POST /kb`, `PUT /kb/{id}`, `DELETE /kb/{id}`: admins and resellers, for their own side only.
- `GET /store/kb?q=` and `GET /store/kb/{id}`: the admins' published public articles, without signing in, on the store page.

The tickets page shows the articles (with the editor for the answering side), and while a customer writes a ticket's subject
it lists the articles that match it. Team logins do not see them, as they do not see tickets.

## Consequences

- No rich text or pictures: a link is written out as an address.
- A reseller's articles are not public: its store page is the admins' page with its plans.
