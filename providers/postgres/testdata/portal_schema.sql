-- Reduced billing schema based on HockeyTeamPortal's legacy.sql at
-- 83ed27d13051b782bf43919332225ee6bd0f1627. All seeded values are synthetic.
CREATE TABLE teams (
    "Id" uuid PRIMARY KEY
);
CREATE TABLE provider_connections (
    "Id" uuid PRIMARY KEY,
    "TeamId" uuid NOT NULL REFERENCES teams ("Id")
);
CREATE TABLE billing_tariffs (
    "Id" uuid PRIMARY KEY,
    "Code" varchar(32) NOT NULL UNIQUE,
    "Title" varchar(80) NOT NULL,
    "PriceMinor" bigint NOT NULL,
    "Currency" varchar(8) NOT NULL,
    "PeriodMonths" integer NOT NULL,
    "IsPublic" boolean NOT NULL,
    "SortOrder" integer NOT NULL
);
CREATE TABLE subscription_plans (
    "Id" uuid PRIMARY KEY,
    "Code" varchar(64) NOT NULL UNIQUE,
    "ProviderPackage" varchar(16) NOT NULL,
    "MonthlyPriceMinor" bigint,
    "Currency" varchar(8) NOT NULL,
    "IsActive" boolean NOT NULL
);
CREATE TABLE team_subscriptions (
    "Id" uuid PRIMARY KEY,
    "TeamId" uuid NOT NULL UNIQUE REFERENCES teams ("Id"),
    "PlanId" uuid NOT NULL REFERENCES subscription_plans ("Id"),
    "Status" varchar(16) NOT NULL,
    "BillingMode" varchar(16) NOT NULL,
    "RenewalMode" varchar(16) NOT NULL,
    "ValidUntil" timestamptz NOT NULL,
    "UpdatedAt" timestamptz NOT NULL
);
CREATE TABLE audit_log (
    "Id" uuid PRIMARY KEY,
    "TeamId" uuid,
    "EntityId" uuid,
    "EntityType" varchar(80) NOT NULL,
    "Action" varchar(80) NOT NULL,
    "Timestamp" timestamptz NOT NULL,
    "DetailsJson" jsonb,
    "ActorUserId" uuid
);
CREATE TABLE notification_outbox (
    "Id" uuid PRIMARY KEY,
    "TeamId" uuid NOT NULL REFERENCES teams ("Id"),
    "ProviderConnectionId" uuid NOT NULL REFERENCES provider_connections ("Id"),
    "Provider" varchar(16) NOT NULL,
    "Kind" varchar(32) NOT NULL,
    "AggregateId" uuid NOT NULL,
    "DedupeKey" varchar(200) NOT NULL,
    "Title" varchar(200) NOT NULL,
    "Body" varchar(4000) NOT NULL,
    "ButtonText" varchar(64),
    "CreatedAt" timestamptz NOT NULL,
    "Status" varchar(24) NOT NULL,
    "Attempts" integer NOT NULL,
    UNIQUE ("ProviderConnectionId", "DedupeKey")
);
