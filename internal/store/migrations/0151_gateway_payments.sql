-- Payments opened at a built-in gateway (Mollie, Razorpay) and not settled yet: XCP asks the gateway how each one ended (ADR-0254).
CREATE TABLE gateway_payments (
    gateway    TEXT NOT NULL,
    ref        TEXT NOT NULL, -- the gateway's id of the payment page
    order_id   TEXT NOT NULL,
    state      TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'paid', 'ended')),
    created_at TEXT NOT NULL,
    PRIMARY KEY (gateway, ref)
) STRICT;
CREATE INDEX gateway_payments_order ON gateway_payments (order_id, state);
