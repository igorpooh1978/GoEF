-- Reduced settlement tables based on HockeyTeamPortal schema at
-- 48c1ef78c31afed6505744b6f1ff3207c67d0f0a.
ALTER TABLE provider_connections
    ADD COLUMN "Provider" varchar(16) NOT NULL DEFAULT 'Telegram',
    ADD COLUMN "State" varchar(24) NOT NULL DEFAULT 'Active',
    ADD COLUMN "Purpose" varchar(24) NOT NULL DEFAULT 'Notifications';

CREATE TABLE team_service_states (
    "TeamId" uuid PRIMARY KEY REFERENCES teams ("Id") ON DELETE RESTRICT,
    "IsSuspended" boolean NOT NULL,
    "UpdatedAt" timestamptz NOT NULL
);

CREATE TABLE subscription_renewals (
    "Id" uuid PRIMARY KEY,
    "SubscriptionId" uuid NOT NULL REFERENCES team_subscriptions ("Id") ON DELETE RESTRICT,
    "PeriodFrom" timestamptz NOT NULL,
    "PeriodTo" timestamptz NOT NULL,
    "Source" varchar(24) NOT NULL,
    "AmountMinor" bigint,
    "Currency" varchar(8),
    "ActorUserId" uuid,
    "CreatedAt" timestamptz NOT NULL,
    UNIQUE ("SubscriptionId", "PeriodFrom", "PeriodTo")
);
