package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/Kaese72/cloud-user-registry/cloudtoken"
	"github.com/Kaese72/huemie-lib/health"
	"github.com/Kaese72/huemie-lib/k8sauth"
	"github.com/Kaese72/huemie-lib/telemetry"
	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humamux"
	"github.com/gorilla/mux"

	"github.com/Kaese72/subscriptions/internal/config"
	"github.com/Kaese72/subscriptions/internal/logging"
	"github.com/Kaese72/subscriptions/internal/persistence/mariadb"
	"github.com/Kaese72/subscriptions/internal/service"
	"github.com/Kaese72/subscriptions/internal/userregistry"
	"github.com/Kaese72/subscriptions/internal/webapp"

	_ "github.com/go-sql-driver/mysql"
)

const usage = `usage: subscription-service <command>

commands:
  api        Run the HTTP API (public and internal listeners)
  daily-job  Renew what renews automatically and cancel unneeded Grace
             Periods once, then exit
`

// internalTrustedServiceAccountNames are the only Kubernetes ServiceAccounts
// allowed to call the internal listener (Consume and Release) -- see
// k8sauth.RequireServiceAccount. Hardcoded, not configuration: it is a
// security boundary of this service, not a per-deployment knob. Empty until
// the first service calls them, so every call is refused. Each caller needs
// its own ServiceAccount: never add "default", which every pod without one
// runs as.
var internalTrustedServiceAccountNames = []string{}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
	mode := os.Args[1]
	if mode != "api" && mode != "daily-job" {
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n%s", mode, usage)
		os.Exit(1)
	}

	// One service name per mode, so they show up as separate nodes in traces.
	shutdownTelemetry := telemetry.Setup(context.Background(), "subscription-service-"+mode)

	var err error
	switch mode {
	case "api":
		err = runAPI()
	case "daily-job":
		err = runDailyJob()
	}
	shutdownTelemetry(context.Background())
	if err != nil {
		logging.Error(err.Error(), context.Background())
		os.Exit(1)
	}
}

func runAPI() error {
	if err := config.Loaded.ValidateAPI(); err != nil {
		return err
	}
	store, err := mariadb.NewMariadbPersistence(config.Loaded.Database)
	if err != nil {
		return err
	}

	// Probes on their own port: /livez never looks at MariaDB (a restart
	// would not bring it back), /readyz does.
	health.Serve(health.DefaultAddr, map[string]health.Check{"mariadb": store.Ping})

	publicKey, err := cloudtoken.LoadPublicKeyFromFile(config.Loaded.Auth.UseTokenRSAPublicKeyPath)
	if err != nil {
		return fmt.Errorf("failed to load RSA public key: %w", err)
	}

	app := webapp.New(
		service.New(store, time.Now),
		store,
		publicKey,
		userregistry.NewClient(config.Loaded.UserRegistry.BaseURL, config.Loaded.UserRegistry.PublicBaseURL, config.Loaded.UserRegistry.ServiceAccountTokenPath),
	)

	router := mux.NewRouter()
	humaConfig := huma.DefaultConfig("subscription-service", "1.0.0")
	humaConfig.OpenAPIPath = webapp.OpenAPIPath
	humaConfig.DocsPath = webapp.DocsPath
	app.Register(humamux.New(router, humaConfig))

	clientset, err := k8sauth.NewInClusterClientset(config.Loaded.Kubernetes.ApiserverProxyURL)
	if err != nil {
		return fmt.Errorf("failed to build in-cluster Kubernetes clientset: %w", err)
	}
	namespace := config.Loaded.Debug.Namespace
	if namespace == "" {
		namespace, err = k8sauth.CurrentNamespace()
		if err != nil {
			return fmt.Errorf("failed to determine this pod's own namespace: %w", err)
		}
	}

	// Internal-only API for other cloud services, on its own port so the
	// public ingress can never route to it. The handlers don't authenticate
	// the caller themselves; this middleware does it for every route.
	internalRouter := mux.NewRouter()
	internalRouter.Use(k8sauth.RequireServiceAccount(clientset, internalTrustedServiceAccountNames, config.Loaded.Internal.TokenAudience, namespace))
	internalHumaConfig := huma.DefaultConfig("subscription-service-internal", "1.0.0")
	internalHumaConfig.OpenAPIPath = "/service/subscriptions-internal/openapi"
	internalHumaConfig.DocsPath = ""
	app.RegisterInternal(humamux.New(internalRouter, internalHumaConfig))

	internalErr := make(chan error, 1)
	go func() {
		internalErr <- http.ListenAndServe(fmt.Sprintf(":%d", config.Loaded.InternalPort), telemetry.Router(internalRouter))
	}()
	publicErr := make(chan error, 1)
	go func() {
		publicErr <- http.ListenAndServe(fmt.Sprintf(":%d", config.Loaded.Port), telemetry.Router(router))
	}()
	select {
	case err := <-internalErr:
		return fmt.Errorf("internal listener: %w", err)
	case err := <-publicErr:
		return fmt.Errorf("public listener: %w", err)
	}
}

// runDailyJob runs the daily job once. It is run by a Kubernetes CronJob, so
// only one copy runs regardless of how many api instances there are.
func runDailyJob() error {
	if err := config.Loaded.ValidateDailyJob(); err != nil {
		return err
	}
	store, err := mariadb.NewMariadbPersistence(config.Loaded.Database)
	if err != nil {
		return err
	}
	defer store.Close()

	ctx := context.Background()
	svc := service.New(store, time.Now)
	// Renew first: a Grace Period that a renewal would extend must not be
	// cancelled first, which would expire the Bundle Instance.
	renewed, skipped, renewErr := svc.RenewDue(ctx, config.Loaded.RenewDaysBefore)
	cancelled, cancelErr := svc.CancelUnneededGracePeriods(ctx)
	logging.Info("daily job finished", ctx, map[string]interface{}{
		"day":                   svc.Today().String(),
		"renewed":               renewed,
		"renewalsSkipped":       skipped,
		"gracePeriodsCancelled": cancelled,
	})
	if renewErr != nil {
		return renewErr
	}
	return cancelErr
}
