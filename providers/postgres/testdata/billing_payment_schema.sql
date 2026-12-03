-- Reduced billing schema based on HockeyTeamPortal's legacy.sql and
-- billing_periods.sql at 48c1ef78c31afed6505744b6f1ff3207c67d0f0a.
ALTER TABLE teams ADD COLUMN "Name" varchar(200) NOT NULL DEFAULT 'Fixture team';

CREATE TABLE billing_payments (
    "Id" uuid PRIMARY KEY,
    "TeamId" uuid NOT NULL REFERENCES teams ("Id") ON DELETE RESTRICT,
    "TariffCode" varchar(32) NOT NULL,
    "PeriodMonths" integer NOT NULL,
    "AmountMinor" bigint NOT NULL,
    "Currency" varchar(8) NOT NULL,
    "ProviderPaymentId" varchar(64) NOT NULL UNIQUE,
    "Status" varchar(24) NOT NULL,
    "ConfirmationUrl" varchar(500),
    "CreatedByUserId" uuid NOT NULL,
    "CreatedAt" timestamptz NOT NULL,
    "AppliedAt" timestamptz,
    "RefundedAt" timestamptz,
    "Rrn" varchar(32),
    "AppliedPeriodFrom" timestamptz,
    "AppliedPeriodTo" timestamptz
);
CREATE INDEX "IX_billing_payments_TeamId" ON billing_payments ("TeamId");
