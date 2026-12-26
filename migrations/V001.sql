-- Groups live in cloud-user-registry's database, so groupId is never a
-- foreign key here. See the README's "Architecture overview".

-- Templates for Subscriptions. Edited or deleted only while no Bundle
-- Instance references them.
CREATE TABLE IF NOT EXISTS bundles (
    id SERIAL PRIMARY KEY,
    name VARCHAR(255) NOT NULL,
    durationDays INT UNSIGNED NOT NULL,
    graceDays INT UNSIGNED NOT NULL,
    -- NULL means unlimited.
    maxActiveInstancesPerGroup INT UNSIGNED NULL,
    purchasable BOOLEAN NOT NULL DEFAULT TRUE,
    createdAt TIMESTAMP DEFAULT CURRENT_TIMESTAMP
);

CREATE TABLE IF NOT EXISTS bundleFeatures (
    bundleId BIGINT UNSIGNED NOT NULL,
    feature VARCHAR(64) NOT NULL,
    allowance INT UNSIGNED NOT NULL,
    PRIMARY KEY (bundleId, feature),
    FOREIGN KEY (bundleId) REFERENCES bundles(id) ON DELETE CASCADE
);

-- One row per "purchase". The foreign key to bundles has no ON DELETE, so a
-- referenced Bundle can't be deleted.
CREATE TABLE IF NOT EXISTS bundleInstances (
    id SERIAL PRIMARY KEY,
    bundleId BIGINT UNSIGNED NOT NULL,
    groupId BIGINT UNSIGNED NOT NULL,
    startDate DATE NOT NULL,
    purchasedBy BIGINT UNSIGNED NOT NULL,
    purchasedAt TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    termsAccepted BOOLEAN NOT NULL,
    deactivatedBy BIGINT UNSIGNED NULL,
    deactivatedAt TIMESTAMP NULL,
    FOREIGN KEY (bundleId) REFERENCES bundles(id)
);

CREATE INDEX idx_bundle_instances_group ON bundleInstances (groupId, bundleId);

-- Start and end dates are inclusive. An end date before the start date means
-- the Subscription never runs (deactivated before it started).
-- graceCancelledDate is the first day it is no longer in its Grace Period.
CREATE TABLE IF NOT EXISTS subscriptions (
    id SERIAL PRIMARY KEY,
    bundleInstanceId BIGINT UNSIGNED NOT NULL,
    groupId BIGINT UNSIGNED NOT NULL,
    feature VARCHAR(64) NOT NULL,
    allowance INT UNSIGNED NOT NULL,
    startDate DATE NOT NULL,
    endDate DATE NOT NULL,
    graceDays INT UNSIGNED NOT NULL,
    graceCancelledDate DATE NULL,
    FOREIGN KEY (bundleInstanceId) REFERENCES bundleInstances(id) ON DELETE CASCADE
);

CREATE INDEX idx_subscriptions_group_feature ON subscriptions (groupId, feature);
CREATE INDEX idx_subscriptions_end ON subscriptions (endDate);

CREATE TABLE IF NOT EXISTS consumption (
    groupId BIGINT UNSIGNED NOT NULL,
    feature VARCHAR(64) NOT NULL,
    distinguisher VARCHAR(255) NOT NULL,
    quantity INT UNSIGNED NOT NULL,
    createdAt TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (groupId, feature, distinguisher)
);

-- One row per Group, locked (SELECT ... FOR UPDATE) by every change that
-- depends on the Group's allowances: Consume, purchasing, deactivating and
-- cancelling Grace Periods. Rows are created on first use.
CREATE TABLE IF NOT EXISTS groupLocks (
    groupId BIGINT UNSIGNED NOT NULL PRIMARY KEY
);
