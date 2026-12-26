package mariadb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Kaese72/huemie-lib/telemetry"
	"github.com/Kaese72/subscriptions/internal/config"
	"github.com/Kaese72/subscriptions/internal/dates"
	"github.com/Kaese72/subscriptions/internal/domain"
	"github.com/Kaese72/subscriptions/internal/persistence"
)

var _ persistence.Store = Persistence{}

type Persistence struct {
	db *sql.DB
}

func NewMariadbPersistence(conf config.DatabaseConfig) (Persistence, error) {
	// time_zone makes CURRENT_TIMESTAMP defaults UTC, matching loc=UTC.
	dsn := fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?parseTime=true&loc=UTC&time_zone=%%27%%2B00%%3A00%%27", conf.User, conf.Password, conf.Host, conf.Port, conf.Database)
	db, err := telemetry.OpenDB("mysql", dsn)
	if err != nil {
		return Persistence{}, err
	}
	return Persistence{db: db}, nil
}

func (m Persistence) Ping(ctx context.Context) error {
	return m.db.PingContext(ctx)
}

func (m Persistence) Close() error {
	return m.db.Close()
}

// querier is what *sql.DB and *sql.Tx have in common.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...interface{}) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...interface{}) *sql.Row
}

type scanner interface {
	Scan(dest ...interface{}) error
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func int64Args(ids []int64) []interface{} {
	out := make([]interface{}, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}

// ---- Bundles ----

const bundleColumns = `b.id, b.name, b.durationDays, b.graceDays, b.maxActiveInstancesPerGroup, b.purchasable, b.createdAt,
	EXISTS (SELECT 1 FROM bundleInstances bi WHERE bi.bundleId = b.id)`

func scanBundle(row scanner) (persistence.Bundle, error) {
	var b persistence.Bundle
	var max sql.NullInt64
	if err := row.Scan(&b.ID, &b.Name, &b.DurationDays, &b.GraceDays, &max, &b.Purchasable, &b.CreatedAt, &b.InUse); err != nil {
		return persistence.Bundle{}, err
	}
	if max.Valid {
		v := int(max.Int64)
		b.MaxActiveInstancesPerGroup = &v
	}
	return b, nil
}

func loadBundleFeatures(ctx context.Context, q querier, bundles []persistence.Bundle) error {
	if len(bundles) == 0 {
		return nil
	}
	ids := make([]int64, len(bundles))
	index := map[int64]int{}
	for i, b := range bundles {
		ids[i] = b.ID
		index[b.ID] = i
		bundles[i].Features = []persistence.BundleFeature{}
	}
	rows, err := q.QueryContext(ctx, `SELECT bundleId, feature, allowance FROM bundleFeatures WHERE bundleId IN (`+placeholders(len(ids))+`) ORDER BY feature`, int64Args(ids)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var bundleID int64
		var f persistence.BundleFeature
		if err := rows.Scan(&bundleID, &f.Feature, &f.Allowance); err != nil {
			return err
		}
		i := index[bundleID]
		bundles[i].Features = append(bundles[i].Features, f)
	}
	return rows.Err()
}

func getBundle(ctx context.Context, q querier, id int64, lock string) (persistence.Bundle, error) {
	b, err := scanBundle(q.QueryRowContext(ctx, `SELECT `+bundleColumns+` FROM bundles b WHERE b.id = ? `+lock, id))
	if err != nil {
		return persistence.Bundle{}, err
	}
	bundles := []persistence.Bundle{b}
	if err := loadBundleFeatures(ctx, q, bundles); err != nil {
		return persistence.Bundle{}, err
	}
	return bundles[0], nil
}

func maxArg(max *int) interface{} {
	if max == nil {
		return nil
	}
	return *max
}

func insertBundleFeatures(ctx context.Context, q querier, bundleID int64, features []persistence.BundleFeature) error {
	for _, f := range features {
		if _, err := q.ExecContext(ctx, `INSERT INTO bundleFeatures (bundleId, feature, allowance) VALUES (?, ?, ?)`, bundleID, f.Feature, f.Allowance); err != nil {
			return err
		}
	}
	return nil
}

func (m Persistence) CreateBundle(ctx context.Context, in persistence.BundleInput) (persistence.Bundle, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return persistence.Bundle{}, err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO bundles (name, durationDays, graceDays, maxActiveInstancesPerGroup, purchasable) VALUES (?, ?, ?, ?, ?)`,
		in.Name, in.DurationDays, in.GraceDays, maxArg(in.MaxActiveInstancesPerGroup), in.Purchasable)
	if err != nil {
		return persistence.Bundle{}, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return persistence.Bundle{}, err
	}
	if err := insertBundleFeatures(ctx, tx, id, in.Features); err != nil {
		return persistence.Bundle{}, err
	}
	if err := tx.Commit(); err != nil {
		return persistence.Bundle{}, err
	}
	return m.GetBundle(ctx, id)
}

func (m Persistence) GetBundle(ctx context.Context, id int64) (persistence.Bundle, error) {
	return getBundle(ctx, m.db, id, "")
}

func (m Persistence) ListBundles(ctx context.Context, onlyPurchasable bool) ([]persistence.Bundle, error) {
	query := `SELECT ` + bundleColumns + ` FROM bundles b`
	if onlyPurchasable {
		query += ` WHERE b.purchasable`
	}
	query += ` ORDER BY b.id`
	rows, err := m.db.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	bundles := []persistence.Bundle{}
	for rows.Next() {
		b, err := scanBundle(rows)
		if err != nil {
			return nil, err
		}
		bundles = append(bundles, b)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := loadBundleFeatures(ctx, m.db, bundles); err != nil {
		return nil, err
	}
	return bundles, nil
}

// lockUnusedBundle locks a Bundle row for writing and fails with
// ErrBundleInUse if a Bundle Instance references it. Purchasing reads the
// Bundle with a shared lock, so the two can't interleave.
func lockUnusedBundle(ctx context.Context, tx *sql.Tx, id int64) error {
	var locked int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM bundles WHERE id = ? FOR UPDATE`, id).Scan(&locked); err != nil {
		return err
	}
	var inUse bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM bundleInstances WHERE bundleId = ?)`, id).Scan(&inUse); err != nil {
		return err
	}
	if inUse {
		return persistence.ErrBundleInUse
	}
	return nil
}

func (m Persistence) UpdateBundle(ctx context.Context, id int64, in persistence.BundleInput) (persistence.Bundle, error) {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return persistence.Bundle{}, err
	}
	defer tx.Rollback()
	if err := lockUnusedBundle(ctx, tx, id); err != nil {
		return persistence.Bundle{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE bundles SET name = ?, durationDays = ?, graceDays = ?, maxActiveInstancesPerGroup = ?, purchasable = ? WHERE id = ?`,
		in.Name, in.DurationDays, in.GraceDays, maxArg(in.MaxActiveInstancesPerGroup), in.Purchasable, id); err != nil {
		return persistence.Bundle{}, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bundleFeatures WHERE bundleId = ?`, id); err != nil {
		return persistence.Bundle{}, err
	}
	if err := insertBundleFeatures(ctx, tx, id, in.Features); err != nil {
		return persistence.Bundle{}, err
	}
	if err := tx.Commit(); err != nil {
		return persistence.Bundle{}, err
	}
	return m.GetBundle(ctx, id)
}

func (m Persistence) DeleteBundle(ctx context.Context, id int64) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := lockUnusedBundle(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM bundles WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (m Persistence) SetBundlePurchasable(ctx context.Context, id int64, purchasable bool) error {
	result, err := m.db.ExecContext(ctx, `UPDATE bundles SET purchasable = ? WHERE id = ?`, purchasable, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		// MariaDB reports 0 rows when the value didn't change, so check that
		// the Bundle exists.
		var found int64
		return m.db.QueryRowContext(ctx, `SELECT id FROM bundles WHERE id = ?`, id).Scan(&found)
	}
	return nil
}

// ---- Subscriptions ----

const subscriptionColumns = `id, bundleInstanceId, groupId, feature, allowance, startDate, endDate, graceDays, graceCancelledDate`

func scanSubscription(row scanner) (domain.Subscription, error) {
	var s domain.Subscription
	var start, end time.Time
	var cancelled sql.NullTime
	if err := row.Scan(&s.ID, &s.BundleInstanceID, &s.GroupID, &s.Feature, &s.Allowance, &start, &end, &s.GraceDays, &cancelled); err != nil {
		return domain.Subscription{}, err
	}
	s.StartDate = dates.Of(start)
	s.EndDate = dates.Of(end)
	if cancelled.Valid {
		c := dates.Of(cancelled.Time)
		s.GraceCancelledDate = &c
	}
	return s, nil
}

func querySubscriptions(ctx context.Context, q querier, where string, args ...interface{}) ([]domain.Subscription, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM subscriptions WHERE `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	subs := []domain.Subscription{}
	for rows.Next() {
		s, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		subs = append(subs, s)
	}
	return subs, rows.Err()
}

func (m Persistence) ListSubscriptionsForGroup(ctx context.Context, groupID int64) ([]domain.Subscription, error) {
	return querySubscriptions(ctx, m.db, `groupId = ?`, groupID)
}

func (m Persistence) GroupFeaturesInGracePeriod(ctx context.Context, day dates.Date) ([]persistence.GroupFeature, error) {
	d := day.String()
	rows, err := m.db.QueryContext(ctx, `SELECT DISTINCT groupId, feature FROM subscriptions
		WHERE endDate >= startDate
		  AND endDate < ?
		  AND DATE_ADD(endDate, INTERVAL graceDays DAY) >= ?
		  AND (graceCancelledDate IS NULL OR graceCancelledDate > ?)
		ORDER BY groupId, feature`, d, d, d)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []persistence.GroupFeature{}
	for rows.Next() {
		var gf persistence.GroupFeature
		if err := rows.Scan(&gf.GroupID, &gf.Feature); err != nil {
			return nil, err
		}
		out = append(out, gf)
	}
	return out, rows.Err()
}

// ---- Bundle Instances ----

const instanceQuery = `SELECT bi.id, bi.bundleId, b.name, bi.groupId, bi.startDate, bi.purchasedBy, bi.purchasedAt, bi.termsAccepted, bi.deactivatedBy, bi.deactivatedAt
	FROM bundleInstances bi JOIN bundles b ON b.id = bi.bundleId`

func scanInstance(row scanner) (persistence.BundleInstance, error) {
	var bi persistence.BundleInstance
	var start time.Time
	var deactivatedBy sql.NullInt64
	var deactivatedAt sql.NullTime
	if err := row.Scan(&bi.ID, &bi.BundleID, &bi.BundleName, &bi.GroupID, &start, &bi.PurchasedBy, &bi.PurchasedAt, &bi.TermsAccepted, &deactivatedBy, &deactivatedAt); err != nil {
		return persistence.BundleInstance{}, err
	}
	bi.StartDate = dates.Of(start)
	if deactivatedBy.Valid {
		v := deactivatedBy.Int64
		bi.DeactivatedBy = &v
	}
	if deactivatedAt.Valid {
		v := deactivatedAt.Time
		bi.DeactivatedAt = &v
	}
	bi.Subscriptions = []domain.Subscription{}
	return bi, nil
}

func queryInstances(ctx context.Context, q querier, where string, args ...interface{}) ([]persistence.BundleInstance, error) {
	rows, err := q.QueryContext(ctx, instanceQuery+` WHERE `+where+` ORDER BY bi.id`, args...)
	if err != nil {
		return nil, err
	}
	instances := []persistence.BundleInstance{}
	for rows.Next() {
		bi, err := scanInstance(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		instances = append(instances, bi)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(instances) == 0 {
		return instances, nil
	}
	ids := make([]int64, len(instances))
	index := map[int64]int{}
	for i, bi := range instances {
		ids[i] = bi.ID
		index[bi.ID] = i
	}
	subs, err := querySubscriptions(ctx, q, `bundleInstanceId IN (`+placeholders(len(ids))+`)`, int64Args(ids)...)
	if err != nil {
		return nil, err
	}
	for _, s := range subs {
		i := index[s.BundleInstanceID]
		instances[i].Subscriptions = append(instances[i].Subscriptions, s)
	}
	return instances, nil
}

func getInstance(ctx context.Context, q querier, id int64) (persistence.BundleInstance, error) {
	instances, err := queryInstances(ctx, q, `bi.id = ?`, id)
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	if len(instances) == 0 {
		return persistence.BundleInstance{}, sql.ErrNoRows
	}
	return instances[0], nil
}

func (m Persistence) GetBundleInstance(ctx context.Context, id int64) (persistence.BundleInstance, error) {
	return getInstance(ctx, m.db, id)
}

func (m Persistence) ListBundleInstances(ctx context.Context, filter persistence.BundleInstanceFilter) ([]persistence.BundleInstance, error) {
	where := `TRUE`
	var args []interface{}
	if filter.GroupID != 0 {
		where += ` AND bi.groupId = ?`
		args = append(args, filter.GroupID)
	}
	if filter.BundleID != 0 {
		where += ` AND bi.bundleId = ?`
		args = append(args, filter.BundleID)
	}
	return queryInstances(ctx, m.db, where, args...)
}

// ---- Consumption ----

func (m Persistence) ListConsumption(ctx context.Context, filter persistence.ConsumptionFilter) ([]persistence.Consumption, error) {
	query := `SELECT groupId, feature, distinguisher, quantity, createdAt FROM consumption WHERE TRUE`
	var args []interface{}
	if filter.GroupID != 0 {
		query += ` AND groupId = ?`
		args = append(args, filter.GroupID)
	}
	if filter.Feature != "" {
		query += ` AND feature = ?`
		args = append(args, filter.Feature)
	}
	query += ` ORDER BY groupId, feature, createdAt, distinguisher`
	rows, err := m.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []persistence.Consumption{}
	for rows.Next() {
		var c persistence.Consumption
		if err := rows.Scan(&c.GroupID, &c.Feature, &c.Distinguisher, &c.Quantity, &c.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m Persistence) ConsumptionTotals(ctx context.Context, groupID int64) (map[string]int, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT feature, SUM(quantity) FROM consumption WHERE groupId = ? GROUP BY feature`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var feature string
		var total int64
		if err := rows.Scan(&feature, &total); err != nil {
			return nil, err
		}
		out[feature] = int(total)
	}
	return out, rows.Err()
}

func deleteConsumption(ctx context.Context, q querier, groupID int64, feature string, distinguisher string) (bool, error) {
	result, err := q.ExecContext(ctx, `DELETE FROM consumption WHERE groupId = ? AND feature = ? AND distinguisher = ?`, groupID, feature, distinguisher)
	if err != nil {
		return false, err
	}
	affected, err := result.RowsAffected()
	return affected > 0, err
}

func (m Persistence) DeleteConsumption(ctx context.Context, groupID int64, feature string, distinguisher string) (bool, error) {
	return deleteConsumption(ctx, m.db, groupID, feature, distinguisher)
}

// ---- Group transactions ----

func (m Persistence) InGroupTx(ctx context.Context, groupID int64, fn func(tx persistence.GroupTx) error) error {
	// The lock row is created outside the transaction: inserting it inside
	// would take a shared lock first, and two transactions upgrading their
	// shared locks deadlock.
	if _, err := m.db.ExecContext(ctx, `INSERT IGNORE INTO groupLocks (groupId) VALUES (?)`, groupID); err != nil {
		return err
	}
	// Read committed: every statement after the lock sees what the previous
	// holder of the lock committed.
	tx, err := m.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var locked int64
	if err := tx.QueryRowContext(ctx, `SELECT groupId FROM groupLocks WHERE groupId = ? FOR UPDATE`, groupID).Scan(&locked); err != nil {
		return err
	}
	if err := fn(groupTx{tx: tx, groupID: groupID}); err != nil {
		return err
	}
	return tx.Commit()
}

type groupTx struct {
	tx      *sql.Tx
	groupID int64
}

func (g groupTx) Subscriptions(ctx context.Context, feature string) ([]domain.Subscription, error) {
	return querySubscriptions(ctx, g.tx, `groupId = ? AND feature = ?`, g.groupID, feature)
}

func (g groupTx) ConsumptionTotal(ctx context.Context, feature string) (int, error) {
	var total int64
	err := g.tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(quantity), 0) FROM consumption WHERE groupId = ? AND feature = ?`, g.groupID, feature).Scan(&total)
	return int(total), err
}

func (g groupTx) ConsumptionExists(ctx context.Context, feature string, distinguisher string) (bool, error) {
	var exists bool
	err := g.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM consumption WHERE groupId = ? AND feature = ? AND distinguisher = ?)`, g.groupID, feature, distinguisher).Scan(&exists)
	return exists, err
}

func (g groupTx) InsertConsumption(ctx context.Context, feature string, distinguisher string, quantity int) error {
	_, err := g.tx.ExecContext(ctx, `INSERT INTO consumption (groupId, feature, distinguisher, quantity) VALUES (?, ?, ?, ?)`, g.groupID, feature, distinguisher, quantity)
	return err
}

func (g groupTx) DeleteConsumption(ctx context.Context, feature string, distinguisher string) error {
	_, err := deleteConsumption(ctx, g.tx, g.groupID, feature, distinguisher)
	return err
}

func (g groupTx) GetBundle(ctx context.Context, id int64) (persistence.Bundle, error) {
	return getBundle(ctx, g.tx, id, "LOCK IN SHARE MODE")
}

func (g groupTx) BundleInstances(ctx context.Context, bundleID int64) ([]persistence.BundleInstance, error) {
	return queryInstances(ctx, g.tx, `bi.groupId = ? AND bi.bundleId = ?`, g.groupID, bundleID)
}

func (g groupTx) GetBundleInstance(ctx context.Context, id int64) (persistence.BundleInstance, error) {
	instances, err := queryInstances(ctx, g.tx, `bi.id = ? AND bi.groupId = ?`, id, g.groupID)
	if err != nil {
		return persistence.BundleInstance{}, err
	}
	if len(instances) == 0 {
		return persistence.BundleInstance{}, sql.ErrNoRows
	}
	return instances[0], nil
}

func (g groupTx) CreateBundleInstance(ctx context.Context, in persistence.NewBundleInstance, subs []domain.Subscription) (int64, error) {
	result, err := g.tx.ExecContext(ctx, `INSERT INTO bundleInstances (bundleId, groupId, startDate, purchasedBy, termsAccepted) VALUES (?, ?, ?, ?, ?)`,
		in.BundleID, g.groupID, in.StartDate.String(), in.PurchasedBy, in.TermsAccepted)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	for _, s := range subs {
		if _, err := g.tx.ExecContext(ctx, `INSERT INTO subscriptions (bundleInstanceId, groupId, feature, allowance, startDate, endDate, graceDays) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, g.groupID, s.Feature, s.Allowance, s.StartDate.String(), s.EndDate.String(), s.GraceDays); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func (g groupTx) MarkBundleInstanceDeactivated(ctx context.Context, id int64, userID int64) error {
	_, err := g.tx.ExecContext(ctx, `UPDATE bundleInstances SET deactivatedBy = ?, deactivatedAt = ? WHERE id = ? AND groupId = ?`, userID, time.Now().UTC(), id, g.groupID)
	return err
}

func (g groupTx) UpdateSubscriptionDates(ctx context.Context, id int64, endDate dates.Date, graceDays int) error {
	_, err := g.tx.ExecContext(ctx, `UPDATE subscriptions SET endDate = ?, graceDays = ? WHERE id = ? AND groupId = ?`, endDate.String(), graceDays, id, g.groupID)
	return err
}

func (g groupTx) CancelGracePeriod(ctx context.Context, id int64, day dates.Date) error {
	_, err := g.tx.ExecContext(ctx, `UPDATE subscriptions SET graceCancelledDate = ? WHERE id = ? AND groupId = ?`, day.String(), id, g.groupID)
	return err
}
