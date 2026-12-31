# Subscriptions

This service keeps track of **Subscriptions**, allowances and **Consumption** in the Humi cloud,
and answers whether a **Group** may consume more of a **Feature**.

The system consists of

* [Subscriptions](#subscriptions-1): what a **Group** is allowed, and when
* [Combined Allowances](#combined-allowances): what a **Group** is allowed on a given day
* [Consumption](#consumption): what a **Group** is actually using
* [Bundles](#bundles): the templates **Subscriptions** are created from

## Dates

All dates are dates, not timestamps, and a day is a UTC day. Start and end dates are both
inclusive: the end date is the last day a **Subscription** is *Active*.

## Features

A **Feature** is a known text string (an enum in this service). Every **Feature** is a count: on/off
features don't exist for now.

| Feature | Counts | Distinguisher | Consumed by |
|---|---|---|---|
| `cloud-connect-expose-on-cloud` | appliances exposed on the cloud through a cloud-connect server instance | appliance ID | *not part of this service's first version* |

Making the consuming services call *Consume* and *Release* is done separately, per **Feature**.

## Subscriptions

A **Subscription** is assigned to a **Group**, not to **Users**. A **Subscription** consists of

* One **Feature**
* Start date
* End date
* Allowance (how many of the **Feature** it provides)
* Grace period (number of days after the end date the **Subscription** is in its **Grace Period**)
* Grace period cancellation date (set when the **Grace Period** is cancelled early)
* The **Bundle Instance** it was created from

The start date, end date and grace period are those of the **Bundle Instance**: they are stored
once, on the **Bundle Instance**, and are always the same for all of its **Subscriptions**. Only
the grace period cancellation date is per **Subscription**, because a **Grace Period** is cancelled
per **Feature**.

**Subscriptions** are never modified directly, by users or administrators. They are created,
renewed and deactivated through **Bundle Instances** (see [Bundles](#bundles)).

### Subscription Status

The *status* of a **Subscription** is calculated from the other fields, never stored.

* *Future*: before the start date
* *Active*: from the start date to the end date
* *Grace Period*: after the end date, until the grace period has passed or was cancelled.
  A **Subscription** with a grace period of 0 never enters this status.
* *Expired*: after the **Grace Period**

### Grace Period

To avoid cutting off access by surprise, a **Subscription** that ends doesn't stop counting
immediately. During its **Grace Period** its allowance counts exactly like an *Active* allowance.

A daily job checks every **Subscription** in its **Grace Period**, after renewing the **Bundle
Instances** that renew automatically (see [Renewing](#renewing-a-bundle-instance)), so a
**Grace Period** is never cancelled just before a renewal would have extended it. If the **Group**'s
**Consumption** of the **Feature** fits within the allowance it would have without that
**Subscription**, the **Grace Period** is cancelled (the grace period cancellation date is
recorded) and the **Subscription** *expires*. Otherwise it stays in its **Grace Period** until the
grace period has passed.

The **Group Members** should eventually be warned while a **Subscription** is in its
**Grace Period**. This waits for a notification system, which doesn't exist yet.

## Combined Allowances

Whether a **Group** may consume is never checked against a single **Subscription**, but against its
**Combined Allowances**. They are per **Group**, **Feature** and day, and consist of

* Active Allowance: the sum over **Subscriptions** that are *Active* that day
* Grace Period Allowance: the sum over **Subscriptions** in their **Grace Period** that day
* Cancelled Grace Period Allowance: the sum over **Subscriptions** whose **Grace Period** was
  cancelled before or on that day

The allowance a **Group** has for a **Feature** on a given day is the *Active Allowance* plus the
*Grace Period Allowance*. New and existing **Consumption** are treated the same.

A **Group** without **Subscriptions** has an allowance of 0 for every **Feature**. That is the
case for new **Groups** and for **Groups** whose **Subscriptions** have all expired.

**Combined Allowances** are calculated from the **Subscriptions** when they are needed, not stored.
A **Group** has only a handful of **Subscriptions**, so this is a few indexed queries, and there is
no derived state to keep in sync when **Subscriptions** are created, deactivated or have their
**Grace Period** cancelled. A cache can be added later if it shows up as a hotspot.

## Consumption

**Consumption** records what a **Group** is actually using of a **Feature**. A **Consumption**
consists of

* **Feature**
* **Group**
* Quantity (generally 1). Fixed once recorded: to change it, release and consume again.
* Distinguisher (the thing that consumes the allowance, e.g. an appliance ID)

`(Feature, Group, Distinguisher)` is unique.

**Consumption** is written by the service that owns the consuming thing, through internal
endpoints. Other services never enforce limits themselves, and they never read **Subscriptions** or
**Combined Allowances** to decide. They ask to consume, and this service answers OK or not OK. All
the allowance logic stays in this service.

* *Consume*: if the distinguisher is already recorded, answers OK and changes nothing, even if the
  **Group** is over its allowance. Otherwise it checks the request against today's
  **Combined Allowances** and records it in the same transaction, or refuses it if it would exceed
  the allowance. The check and the record happen under a lock per **Group** and **Feature**, so
  two concurrent requests can't both take the last unit of allowance.
* *Release*: removes the record when the thing goes away (e.g. the appliance is deleted).
  Releasing something that isn't recorded succeeds.

The distinguisher is often only known once the thing exists (e.g. an auto-increment appliance ID),
so the owning service:

1. Creates the thing in a local transaction, without committing.
2. Calls *Consume*. If it is refused, it rolls back.
3. Commits. If the commit fails, it calls *Release*.

A crash between a successful *Consume* and the commit leaves an orphaned **Consumption** record.
This is accepted for now: an administrator can list and delete **Consumption** records.

### Over the allowance

A **Group** can end up consuming more than its allowance, e.g. when a **Subscription** expires.
Then only new distinguishers are refused; everything already consumed keeps working. Revoking
existing **Consumption** will be designed later.

## Bundles

A **Bundle** is a template for creating a set of **Subscriptions**. Each "purchase" of a **Bundle**
creates a **Bundle Instance** and its **Subscriptions**.

A **Bundle** consists of

* Name
* A list of **Features**, each with an allowance
* Duration, in days
* Grace period, in days
* Maximum number of *Active* **Bundle Instances** per **Group** (unlimited if not set). A
  **Bundle Instance** counts as *Active* while its **Subscriptions** are *Active*; *Future*
  instances and instances in their **Grace Period** don't count.
* Whether it can be purchased
* Whether its **Bundle Instances** can be renewed (on by default). Turn it off for e.g. a free
  trial, which would otherwise never end.

A **Bundle Instance** consists of

* The **Bundle** it came from
* The **Group** it belongs to
* Start date, chosen when purchasing. It may be in the past, so the **Subscriptions** are
  *Active* immediately, or in the future, e.g. to continue after a **Subscription** that is about
  to end. There is no limit in either direction.
* Who purchased it, and when
* That the terms were accepted (a boolean for now)
* Who deactivated it, and when, if it was deactivated
* Whether it renews automatically (off unless chosen when purchasing; can be switched later)
* Its [history](#bundle-instance-history)

Purchasing gives the **Bundle Instance** an end date of start date + duration - 1 (the end date
is inclusive) and the **Bundle**'s grace period, and creates one **Subscription** per **Feature**
in the **Bundle**. After that nothing is inherited: the link to the **Bundle** only records where the
**Bundle Instance** came from.

A **Bundle Instance** can be renewed while it is *Active* or in its **Grace Period** (see
[Renewing](#renewing-a-bundle-instance)). Once it has *expired*, the **Group** purchases again.

Payment is out of scope. "Purchasing" means accepting the terms of a **Bundle**. Free tiers are
ordinary **Bundles** set up by an administrator.

### Administrator actions on Bundles

* Create **Bundles**.
* Edit and delete a **Bundle**, but only while no **Bundle Instance** references it.
* Once a **Bundle Instance** references it, only mark it as purchasable or not, and renewable or
  not. Both can be changed at any time. Retiring a **Bundle** completely means turning off both.
* Deactivate **Bundle Instances** (see below).
* List and delete **Consumption** records, to clean up orphans.

Administrators can't create **Bundle Instances** for a **Group** themselves for now.

### Group actions on Bundles

Any **Group** admin (the owner is always an admin) can

* Purchase a **Bundle** for the **Group**, accepting its terms and choosing the start date. This
  is refused if the **Bundle** isn't purchasable, or if the **Group** would have more than the
  maximum number of *Active* **Bundle Instances** of it on any day. Automatic renewal can be
  switched on while purchasing; it is off unless chosen.
* Renew ("extend") a **Bundle Instance** of the **Group** by hand.
* Switch automatic renewal of a **Bundle Instance** on or off, until it has *expired* or been
  deactivated.
* Deactivate a **Bundle Instance** of the **Group**.

### Renewing a Bundle Instance

Renewing extends the existing **Bundle Instance**; it doesn't create a new one.

* Every **Subscription** of the **Bundle Instance** gets the same new end date: the current end
  date + the **Bundle**'s duration. It counts from the current end date, not from today, so the
  periods stay back to back even when renewing during the **Grace Period**. The **Grace Period**
  moves along to after the new end date.
* Only a **Bundle Instance** that is *Active* or in its **Grace Period** can be renewed. *Future*,
  *expired* (including a **Grace Period** the daily job cancelled) and deactivated instances can't.
* The **Bundle** must still be renewable. It doesn't need to be purchasable: that only concerns new
  purchases.
* The added days are checked against the maximum number of *Active* **Bundle Instances**, like a
  purchase.
* Renewing is the same operation whether a **Group** admin does it by hand or the daily job does it
  automatically. A **Group** admin may renew at any time while it is renewable, also long before
  the end date, adding another period each time.
* The daily job renews a **Bundle Instance** that renews automatically once its end date is a few
  days away (`RENEW_DAYS_BEFORE`, 3 by default), or has passed but it is still in its **Grace
  Period**, which serves as the window to retry in if a run fails. Running it twice does no
  harm: it only extends an instance whose end date is still the one it read.
* When an automatic renewal can't be made (the **Bundle** isn't renewable any more, or the maximum
  would be exceeded), it is skipped and recorded in the [history](#bundle-instance-history). The
  instance then runs out normally. The skip is recorded once per end date, not every day.

Payment being out of scope, a renewal is free. Once payment exists, each renewal is the point to
charge.

### Deactivating a Bundle Instance

Administrators and **Group** admins deactivate the same way. Deactivating ends all the
**Subscriptions** of the **Bundle Instance**: the end date becomes yesterday, so they stop being
*Active* today. The one deactivating chooses the grace period, counted from the day of
deactivation, from 0 up to however many days keep the **Grace Period** within the current end
date (including any renewals) plus grace period. A **Subscription** already in its **Grace Period**
can have it shortened the same way, but not extended. Deactivating also switches off automatic
renewal, and a deactivated **Bundle Instance** can't be renewed.

A **Bundle Instance** deactivated before or on its start date *expires* immediately: its
**Subscriptions** never become *Active* and get no **Grace Period**. (An end date before the start
date is how this is recorded.)

A **Bundle Instance** can be deactivated once.

### Bundle Instance history

Every action on a **Bundle Instance** is recorded as an entry in its history, which **Group**
members and administrators can read:

* Purchased (start date, end date, whether it renews automatically)
* Automatic renewal switched on or off
* Renewed, by hand or automatically (previous and new end date)
* Automatic renewal skipped (the end date it was for, and why)
* Deactivated (new end date and grace period)
* **Grace Period** cancelled by the daily job

Each entry records when it happened and who did it: a **User**, or the daily job. Entries are
never changed or deleted.

# Architecture overview

* Written in Go
* Uses the same HTTP server tools as the other Humi microservices (huma)
* Runs as multiple instances
* Has its own database, database user and secret (see
  `huemie-gitops-base/cloud/base/subscription-service/`, whose README covers the secrets to create
  before the first sync)
* Sends events via RabbitMQ once there are events to send
* The daily job runs as a Kubernetes CronJob, using the same binary in a separate mode, so only
  one copy runs regardless of the number of instances. It is idempotent, so running it twice
  does no harm.
* Platform administrators are checked live against cloud-user-registry, like appliance-registry
  does. **Group** admin rights are also checked against cloud-user-registry (see
  [Group admins](#group-admins)).
* Every change that depends on a **Group**'s allowances (*Consume*, *Release*, purchasing,
  deactivating, cancelling **Grace Periods**) runs in a transaction holding a lock on that
  **Group**'s row in `groupLocks`, so two instances can't both hand out the last unit of
  allowance.
* **Group** deletion isn't handled yet. A soft-deletion mechanism with a background cleanup job is
  planned for later.
* Health probes on their own port via `huemie-lib/health` (`/livez` never checks MariaDB,
  `/readyz` does), and telemetry via `huemie-lib/telemetry`.
* Every action on a **Bundle Instance** is recorded in its
  [history](#bundle-instance-history). There is no other audit log, e.g. of refused *Consume*
  calls.

## Group admins

Purchasing and deactivating require the caller to be a member and an admin of the **Group** in
their use token, checked live on every request:

* Membership: cloud-user-registry's internal
  `/service/cloud-user-registry-internal/v0/groups/{groupId}/members/{userId}`, called as this service's
  own Kubernetes ServiceAccount.
* Admin: cloud-user-registry's internal endpoints don't say whether a member is an admin, so this
  service asks its public `/service/cloud-user-registry/v0/groups/current` with the user's own token
  (in-cluster, at `user-registry.public-base-url`). Once cloud-user-registry's internal member
  endpoint also returns the admin flag, this second call can go.

Reading (bundles, the **Group**'s **Bundle Instances**, allowances) only requires a valid use
token; the **Group** is the one in the token.

## Caller package

The service publishes a small public Go package with the request and response types of the
internal endpoints, and a client for *Consume* and *Release*. Services that consume a **Feature**
use it instead of defining their own types, and it includes the **Feature** names.

It is kept deliberately small and stable: every change to it means tagging this service and
bumping every caller.

It lives in `consumption/` (`github.com/Kaese72/subscriptions/consumption`):

```go
client := consumption.NewClient("http://subscription-service:8081", serviceAccountTokenPath)
resp, err := client.Consume(ctx, consumption.ConsumeRequest{
	GroupID:       groupID,
	Feature:       consumption.FeatureCloudConnectExposeOnCloud,
	Distinguisher: strconv.FormatInt(applianceID, 10),
})
if consumption.IsRefused(err) {
	// Over the allowance: don't create the thing.
} else if err != nil {
	// The question couldn't be answered.
}
```

`serviceAccountTokenPath` is the caller's own projected Kubernetes ServiceAccount token, issued for
the audience `humi-subscription-service-internal`. To add a caller, give it its own ServiceAccount
and add that to `internalTrustedServiceAccountNames` in `main.go`, and allow it in the NetworkPolicy
(both directions).

## Endpoints

HTTP endpoints are formatted as `/service/subscriptions/vX/...`, where `vX` is bumped when we need
to make backwards incompatible changes (starting at `v0`). The prefix is chosen so it can't collide
with a cloud-ui page: the cloud ingress routes by path prefix, and everything else goes to
cloud-ui.

* User endpoints: `/service/subscriptions/v0/...`
* Admin endpoints: `/service/subscriptions/v0/admin/...`
* Internal endpoints (*Consume*, *Release*): served on a separate internal-only listener that the
  ingress never routes, like cloud-user-registry's port 8081. Callers authenticate as their own
  Kubernetes ServiceAccount, verified with the TokenReview API (`huemie-lib/k8sauth`).

Renaming the other services' endpoints to the same `-service` scheme is planned for later.

The conventions follow the other cloud services (appliance-registry, cloud-user-registry), even
though they differ from device-store's and will likely be aligned later:

* JSON fields are camelCase (`groupId`, `startDate`).
* List endpoints filter with plain query parameters (e.g. `?groupId=12&status=active`), not
  device-store's JSON `filters`/`sort` parameters.
* OpenAPI and docs are served at `/service/subscriptions/openapi` and `/service/subscriptions/docs`,
  without auth.
* List endpoints are not paginated, like the other cloud services.
* Dates are `YYYY-MM-DD` strings, in UTC.

### User endpoints (port 8080, use token)

All act on the **Group** in the caller's use token.

| Method | Path | |
|---|---|---|
| GET | `/service/subscriptions/v0/features` | Known **Features** |
| GET | `/service/subscriptions/v0/bundles` | Purchasable **Bundles** |
| GET | `/service/subscriptions/v0/bundle-instances` | The **Group**'s **Bundle Instances**, with their **Subscriptions** and statuses |
| POST | `/service/subscriptions/v0/bundle-instances` | Purchase: `{bundleId, startDate, termsAccepted, autoRenew}` (`autoRenew` optional, default false). **Group** admins only |
| GET | `/service/subscriptions/v0/bundle-instances/{id}` | One **Bundle Instance** |
| POST | `/service/subscriptions/v0/bundle-instances/{id}/renew` | Renew by hand, adding one period. **Group** admins only |
| PUT | `/service/subscriptions/v0/bundle-instances/{id}/auto-renew` | `{autoRenew}`. **Group** admins only |
| GET | `/service/subscriptions/v0/bundle-instances/{id}/history` | The instance's [history](#bundle-instance-history), oldest first |
| POST | `/service/subscriptions/v0/bundle-instances/{id}/deactivate` | Deactivate: `{graceDays}`. **Group** admins only |
| GET | `/service/subscriptions/v0/allowances?date=` | **Combined Allowances** and **Consumption** per **Feature** (default today) |

### Admin endpoints (port 8080, use token of a platform admin)

| Method | Path | |
|---|---|---|
| GET, POST | `/service/subscriptions/v0/admin/bundles` | List (with `inUse`) and create **Bundles** |
| GET, PUT, DELETE | `/service/subscriptions/v0/admin/bundles/{id}` | Get, replace and delete; 409 once in use |
| PUT | `/service/subscriptions/v0/admin/bundles/{id}/purchasable` | `{purchasable}`, allowed any time |
| PUT | `/service/subscriptions/v0/admin/bundles/{id}/renewable` | `{renewable}`, allowed any time |
| GET | `/service/subscriptions/v0/admin/bundle-instances?groupId=&bundleId=` | **Bundle Instances** of every **Group** |
| GET | `/service/subscriptions/v0/admin/bundle-instances/{id}/history` | Any **Group**'s instance history |
| POST | `/service/subscriptions/v0/admin/bundle-instances/{id}/deactivate` | Deactivate any **Group**'s **Bundle Instance** |
| GET | `/service/subscriptions/v0/admin/groups/{groupId}/allowances?date=` | A **Group**'s **Combined Allowances** |
| GET | `/service/subscriptions/v0/admin/consumption?groupId=&feature=` | **Consumption** records |
| DELETE | `/service/subscriptions/v0/admin/consumption?groupId=&feature=&distinguisher=` | Delete one (orphan cleanup) |

### Internal endpoints (port 8081, Kubernetes ServiceAccount token)

| Method | Path | |
|---|---|---|
| POST | `/service/subscriptions-internal/v0/consumption/consume` | *Consume*: `{groupId, feature, distinguisher, quantity?}` → `{alreadyConsumed, allowance, consumed}` |
| POST | `/service/subscriptions-internal/v0/consumption/release` | *Release*: `{groupId, feature, distinguisher}` |

A refused *Consume* is a `409 Conflict`, with a problem JSON body that also carries the
**Group**'s `allowance` and what it has `consumed`.

# Running

One binary, two modes:

* `subscription-service api`: the public listener (`PORT`, 8080), the internal listener
  (`INTERNAL_PORT`, 8081) and health probes (8090: `/livez`, `/readyz`). This is the image's
  default command.
* `subscription-service daily-job`: cancels unneeded **Grace Periods** for today, then exits.
  Meant for a Kubernetes CronJob shortly after midnight UTC; it only needs the database settings.

Database migrations are applied by the migrater image (`Dockerfile.migrater`, Flyway) from
`migrations/`.

## Configuration

| Variable | Default | |
|---|---|---|
| `DATABASE_HOST` | | required |
| `DATABASE_PORT` | `3306` | |
| `DATABASE_USER` | | |
| `DATABASE_PASSWORD` | | |
| `DATABASE_DATABASE` | `subscriptions` | |
| `AUTH_USE_TOKEN_RSA_PUBLIC_KEY_PATH` | | api: cloud-user-registry's public key |
| `USER_REGISTRY_BASE_URL` | `http://cloud-user-registry:8081` | api: its internal listener |
| `USER_REGISTRY_PUBLIC_BASE_URL` | `http://cloud-user-registry:8080` | api: its public listener |
| `USER_REGISTRY_SERVICE_ACCOUNT_TOKEN_PATH` | | api: this pod's projected ServiceAccount token for the audience `humi-cloud-user-registry-internal` |
| `PORT` | `8080` | |
| `INTERNAL_PORT` | `8081` | |
| `INTERNAL_TOKEN_AUDIENCE` | `humi-subscription-service-internal` | api: audience callers' ServiceAccount tokens must be issued for |
| `KUBERNETES_APISERVER_PROXY_URL` | | api: HTTP CONNECT proxy to reach the Kubernetes API through |
| `DEBUG_NAMESPACE` | | api: local development only, the namespace callers must be in when not running in a pod |
| `RENEW_DAYS_BEFORE` | `3` | daily-job: how many days before its end date a **Bundle Instance** that renews automatically is renewed |

## Development

```sh
go test -short ./...   # unit and HTTP tests
go test ./...          # also the MariaDB integration tests (needs Docker)
go build -o subscription-service .
```
