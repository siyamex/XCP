# ADR-0233: Events as chat messages to Slack, Discord or Telegram

- Status: accepted
- Date: 2026-12-29
- Feature: M12 other notification channels (P2)

## Context

Events reached staff by email and by signed webhooks (ADR-0105). Getting them into a team chat meant writing a
small bridge that read the signed JSON and posted to the chat.

## Decision

- A webhook has a **format** (`webhooks.format`, migration 0140):
  - `json`: the signed event, as before, and the default;
  - `slack`: posts `{"text"}` to an incoming webhook. Mattermost, Rocket.Chat and Google Chat take the same body;
  - `discord`: posts `{"content"}` to a channel webhook;
  - `telegram`: posts `{"chat_id","text"}` to `https://api.telegram.org/bot<token>/sendMessage`. The chat comes
    from the address's `chat_id`, which is required.
- A chat message is one line: the event, the account (user name and domain) if there is one, and the event's plain
  data fields sorted by name, up to 1500 characters. Nested data is left out.
- Everything else is unchanged: the events a hook asks for, retries, switching off after failures, the delivery
  log (it keeps the JSON event), and the address checks. The webhooks page asks for the format and shows the
  address to paste for each.

## Consequences

- A chat address holds its own secret (the Slack or Discord path, or the bot token). It is shown to the hook's
  owner like any webhook address, and is never logged or audited (the audit keeps the host only).
- SMS is not built in. An SMS gateway with an HTTP API can take the signed JSON through a small bridge.
  `shortcut: no SMS channel; add a format when a provider is chosen.`
