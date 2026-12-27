-- Start date, end date and grace days belong to the Bundle Instance: every
-- Subscription of an instance always has the same ones, so they are stored
-- once. graceCancelledDate stays on the Subscription, because Grace Periods
-- are cancelled per Feature.

ALTER TABLE bundleInstances
    ADD COLUMN endDate DATE NULL,
    ADD COLUMN graceDays INT UNSIGNED NULL;

-- Until now, deactivation left Subscriptions that had already expired (their
-- Grace Period cancelled) untouched, so the Subscriptions of a deactivated
-- instance can differ. Deactivation only ever shortens, so take the earliest
-- end date and the earliest Grace Period end.
UPDATE bundleInstances bi
JOIN (
    SELECT bundleInstanceId,
           MIN(endDate) AS endDate,
           MIN(DATE_ADD(endDate, INTERVAL graceDays DAY)) AS graceEnd
    FROM subscriptions
    GROUP BY bundleInstanceId
) s ON s.bundleInstanceId = bi.id
SET bi.endDate = s.endDate,
    bi.graceDays = DATEDIFF(s.graceEnd, s.endDate);

-- An instance without Subscriptions (a Bundle without Features) gets the
-- dates it would have been purchased with.
UPDATE bundleInstances bi
JOIN bundles b ON b.id = bi.bundleId
SET bi.endDate = DATE_ADD(bi.startDate, INTERVAL CAST(b.durationDays AS SIGNED) - 1 DAY),
    bi.graceDays = b.graceDays
WHERE bi.endDate IS NULL;

ALTER TABLE bundleInstances
    MODIFY COLUMN endDate DATE NOT NULL,
    MODIFY COLUMN graceDays INT UNSIGNED NOT NULL;

CREATE INDEX idx_bundle_instances_end ON bundleInstances (endDate);

DROP INDEX idx_subscriptions_end ON subscriptions;

ALTER TABLE subscriptions
    DROP COLUMN startDate,
    DROP COLUMN endDate,
    DROP COLUMN graceDays;
