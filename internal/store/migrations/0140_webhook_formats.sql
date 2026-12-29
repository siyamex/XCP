-- ADR-0233: a webhook posts signed JSON, or a chat message to Slack, Discord or Telegram.
ALTER TABLE webhooks ADD COLUMN format TEXT NOT NULL DEFAULT 'json' CHECK (format IN ('json', 'slack', 'discord', 'telegram'));
