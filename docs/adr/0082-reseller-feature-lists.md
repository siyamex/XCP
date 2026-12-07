# ADR-0082: A reseller's own feature lists

- Status: accepted
- Date: 2026-12-07
- Feature: RSL-PKG-02 (own feature lists: only a subset of the admin-allowed features)

## Context

A reseller can make packages (RSL-PKG-01) but only with the admin's feature
lists, so a reseller who wants a "mail only" plan or a plan without the web
application firewall had to ask the admin to make a list for them.

## Decision

- **A reseller makes lists of their own**, with the same form and checks as the
  admin's (name, known features, catalog order). Feature lists already have an
  owner (`owner_id`) and a name that is unique per owner, so a reseller's list
  may have the name of one of the admin's.
- **The limit: only features the admin's lists offer.** The union of the features
  of all the admin's lists is what a reseller may use; any other feature is
  refused with a validation error on `features`. This needs no new setting: the
  admin controls what resellers can sell by what the admin's own lists contain
  (so a feature kept out of every list, like `ssh` or `compilers`, stays out).
  A later change that removes a feature from the admin's lists does not take it
  away from a reseller's existing lists; it only stops them adding it again.
- **Seeing and changing**: a reseller sees the admin's lists (to use in their
  packages, marked as the server's) and their own; they can change and delete
  only their own, and the admin's give 403. Another reseller's lists are "not
  found", and the admin does not see a reseller's lists. A package of a reseller
  may use the admin's lists or their own, never another reseller's.
- **Deleting** a list that a package uses is refused (409), as for the admin's.
- The list response says which lists are the caller's (`own`) so the page can
  offer the edit button, and the editor shows the features the admin does not
  offer as unavailable.

## Consequences

- Editing a reseller's list changes the features of every customer on a package
  that uses it, at once, as editing an admin's list does.
- Not done: a per-reseller allowance of features set by the admin (the union of
  the admin's lists is the allowance), and sharing a list between resellers.
