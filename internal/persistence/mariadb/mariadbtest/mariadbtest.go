// Package mariadbtest starts a throwaway MariaDB container for tests, applies
// every migration in migrations/ (the real SQL files), and connects a
// mariadb.Persistence to it. It needs Docker.
package mariadbtest

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"

	tcmariadb "github.com/testcontainers/testcontainers-go/modules/mariadb"

	"github.com/Kaese72/subscriptions/internal/config"
	"github.com/Kaese72/subscriptions/internal/persistence/mariadb"

	_ "github.com/go-sql-driver/mysql"
)

// Setup returns a Persistence connected to a fresh, migrated database. The
// container is removed when the test completes.
func Setup(t *testing.T) mariadb.Persistence {
	t.Helper()
	if testing.Short() {
		t.Skip("needs Docker; skipped with -short")
	}
	ctx := context.Background()

	container, err := tcmariadb.Run(ctx, "mariadb:11",
		tcmariadb.WithDatabase("subscriptions"),
		tcmariadb.WithUsername("subscriptions"),
		tcmariadb.WithPassword("subscriptions"),
	)
	if err != nil {
		t.Fatalf("failed to start mariadb container: %v", err)
	}
	t.Cleanup(func() {
		if err := container.Terminate(context.Background()); err != nil {
			t.Logf("failed to terminate mariadb container: %v", err)
		}
	})

	endpoint, err := container.PortEndpoint(ctx, "3306/tcp", "")
	if err != nil {
		t.Fatalf("failed to get container endpoint: %v", err)
	}
	host, portString, err := net.SplitHostPort(endpoint)
	if err != nil {
		t.Fatalf("failed to parse container endpoint %q: %v", endpoint, err)
	}
	port, err := strconv.Atoi(portString)
	if err != nil {
		t.Fatalf("failed to parse container port %q: %v", portString, err)
	}

	conf := config.DatabaseConfig{Host: host, Port: port, User: "subscriptions", Password: "subscriptions", Database: "subscriptions"}
	applyMigrations(t, conf)

	store, err := mariadb.NewMariadbPersistence(conf)
	if err != nil {
		t.Fatalf("failed to connect to test database: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func migrationsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "migrations")
}

func applyMigrations(t *testing.T, conf config.DatabaseConfig) {
	t.Helper()
	db, err := sql.Open("mysql", fmt.Sprintf("%s:%s@tcp(%s:%d)/%s?multiStatements=true", conf.User, conf.Password, conf.Host, conf.Port, conf.Database))
	if err != nil {
		t.Fatalf("failed to open database: %v", err)
	}
	defer db.Close()

	dir := migrationsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("failed to read migrations directory: %v", err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			files = append(files, entry.Name())
		}
	}
	sort.Strings(files)
	for _, file := range files {
		content, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatalf("failed to read migration %s: %v", file, err)
		}
		if _, err := db.Exec(string(content)); err != nil {
			t.Fatalf("failed to apply migration %s: %v", file, err)
		}
	}
}
