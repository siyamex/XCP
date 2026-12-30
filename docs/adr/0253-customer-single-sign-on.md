# ADR-0253: Customers and resellers sign in through the identity provider

Status: accepted (2026-12-30)

## Decision

- ADR-0109 let admins sign in with an OpenID Connect provider such as Google. An admin can now allow it for customers and resellers too. It is off by default.
- The email address decides. An address that an admin login has never signs in anyone else, and one that several customers share signs in nobody.
- For customers the provider must have verified the address, whatever is chosen for admins.
- A login with two-step verification or a passkey keeps using the password: the provider does not replace a second factor the customer chose.
- The button shows only at the panel address that is registered at the provider, because the sign-in ends there. A reseller's own panel address does not show it.
- The list of allowed email domains is for admins. Customers have addresses everywhere.
