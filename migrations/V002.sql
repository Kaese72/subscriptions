-- Renewal and Bundle Instance history. See the README's "Renewing a Bundle
-- Instance" and "Bundle Instance history".

ALTER TABLE bundles ADD COLUMN renewable BOOLEAN NOT NULL DEFAULT TRUE;

ALTER TABLE bundleInstances ADD COLUMN autoRenew BOOLEAN NOT NULL DEFAULT FALSE;

-- One row per action on a Bundle Instance, never changed or deleted. userId
-- is NULL for the daily job. Which of the other columns are set depends on
-- type:
--   purchased             endDate, autoRenew
--   autoRenewEnabled      -
--   autoRenewDisabled     -
--   renewed               previousEndDate, endDate
--   renewalSkipped        endDate (the end date it was for), reason
--   deactivated           endDate, graceDays
--   gracePeriodCancelled  feature
CREATE TABLE IF NOT EXISTS bundleInstanceEvents (
    id SERIAL PRIMARY KEY,
    bundleInstanceId BIGINT UNSIGNED NOT NULL,
    type VARCHAR(32) NOT NULL,
    userId BIGINT UNSIGNED NULL,
    occurredAt TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    previousEndDate DATE NULL,
    endDate DATE NULL,
    graceDays INT UNSIGNED NULL,
    autoRenew BOOLEAN NULL,
    feature VARCHAR(64) NULL,
    reason VARCHAR(255) NULL,
    FOREIGN KEY (bundleInstanceId) REFERENCES bundleInstances(id) ON DELETE CASCADE
);

CREATE INDEX idx_bundle_instance_events_instance ON bundleInstanceEvents (bundleInstanceId, type);

-- Give Bundle Instances that already exist the history they would have had:
-- their purchase and, if deactivated, their deactivation. The dates are what
-- their Subscriptions say now, which for a deactivated one is after the
-- deactivation.
INSERT INTO bundleInstanceEvents (bundleInstanceId, type, userId, occurredAt, endDate, autoRenew)
SELECT bi.id, 'purchased', bi.purchasedBy, bi.purchasedAt,
       CASE WHEN bi.deactivatedAt IS NULL THEN (SELECT MAX(s.endDate) FROM subscriptions s WHERE s.bundleInstanceId = bi.id) END,
       FALSE
FROM bundleInstances bi;

INSERT INTO bundleInstanceEvents (bundleInstanceId, type, userId, occurredAt, endDate, graceDays)
SELECT bi.id, 'deactivated', bi.deactivatedBy, bi.deactivatedAt,
       (SELECT MAX(s.endDate) FROM subscriptions s WHERE s.bundleInstanceId = bi.id),
       (SELECT MAX(s.graceDays) FROM subscriptions s WHERE s.bundleInstanceId = bi.id)
FROM bundleInstances bi
WHERE bi.deactivatedAt IS NOT NULL;
