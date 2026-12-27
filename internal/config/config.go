package config

import (
	"context"
	"os"
	"strings"

	"github.com/pkg/errors"
	"github.com/spf13/viper"

	"github.com/Kaese72/subscriptions/internal/logging"
)

type DatabaseConfig struct {
	Host     string `json:"host" mapstructure:"host"`
	Port     int    `json:"port" mapstructure:"port"`
	User     string `json:"user" mapstructure:"user"`
	Password string `json:"password" mapstructure:"password"`
	Database string `json:"database" mapstructure:"database"`
}

func (conf DatabaseConfig) Validate() error {
	if conf.Host == "" {
		return errors.New("must supply database host")
	}
	return nil
}

// AuthConfig configures how users are authenticated in the api mode: with a
// use token issued by cloud-user-registry, verified with
// UseTokenRSAPublicKeyPath. Other cloud services are authenticated on the
// internal listener instead; see InternalConfig.
type AuthConfig struct {
	UseTokenRSAPublicKeyPath string `json:"use-token-rsa-public-key-path" mapstructure:"use-token-rsa-public-key-path"`
}

func (conf AuthConfig) Validate() error {
	if conf.UseTokenRSAPublicKeyPath == "" {
		return errors.New("must supply auth use-token-rsa-public-key-path")
	}
	return nil
}

// UserRegistryConfig points at cloud-user-registry. BaseURL is its internal
// listener (membership and platform admin checks, authenticated with this
// pod's own projected, audience-bound Kubernetes ServiceAccount token, read
// from ServiceAccountTokenPath). PublicBaseURL is its
// public listener, used to read whether a user is an admin of their current
// Group with the user's own token; see the README's "Group admins".
type UserRegistryConfig struct {
	BaseURL                 string `json:"base-url" mapstructure:"base-url"`
	PublicBaseURL           string `json:"public-base-url" mapstructure:"public-base-url"`
	ServiceAccountTokenPath string `json:"service-account-token-path" mapstructure:"service-account-token-path"`
}

func (conf UserRegistryConfig) Validate() error {
	if conf.BaseURL == "" {
		return errors.New("must supply user-registry base-url")
	}
	if conf.PublicBaseURL == "" {
		return errors.New("must supply user-registry public-base-url")
	}
	if conf.ServiceAccountTokenPath == "" {
		return errors.New("must supply user-registry service-account-token-path")
	}
	return nil
}

// InternalConfig configures the internal listener used only by other cloud
// services, each authenticated as its own Kubernetes ServiceAccount via the
// TokenReview API (huemie-lib/k8sauth).
type InternalConfig struct {
	// TokenAudience is the audience a caller's ServiceAccount token must have
	// been issued for. Must match the `audience` on the callers' projected
	// ServiceAccount token volumes.
	TokenAudience string `json:"token-audience" mapstructure:"token-audience"`
}

func (conf InternalConfig) Validate() error {
	if conf.TokenAudience == "" {
		return errors.New("must supply internal token-audience")
	}
	return nil
}

// KubernetesConfig configures this process's own Kubernetes clientset, used
// to verify the ServiceAccount tokens presented to the internal listener.
type KubernetesConfig struct {
	// ApiserverProxyURL, if set, routes TokenReview calls through an HTTP
	// CONNECT proxy dedicated to reaching the apiserver -- see
	// huemie-lib/k8sauth.NewInClusterClientset for why this is its own
	// setting rather than a generic HTTPS_PROXY env var.
	ApiserverProxyURL string `json:"apiserver-proxy-url" mapstructure:"apiserver-proxy-url"`
}

// DebugConfig holds settings that exist only to make local development
// possible and must never be set in a real deployment.
type DebugConfig struct {
	// Namespace overrides huemie-lib/k8sauth.CurrentNamespace() for the
	// internal listener's ServiceAccount check. Only needed when running
	// outside a pod. Left empty, the real namespace is read as normal.
	Namespace string `json:"namespace" mapstructure:"namespace"`
}

type Config struct {
	Database     DatabaseConfig     `json:"database" mapstructure:"database"`
	Auth         AuthConfig         `json:"auth" mapstructure:"auth"`
	UserRegistry UserRegistryConfig `json:"user-registry" mapstructure:"user-registry"`
	Port         int                `json:"port" mapstructure:"port"`
	InternalPort int                `json:"internal-port" mapstructure:"internal-port"`
	Internal     InternalConfig     `json:"internal" mapstructure:"internal"`
	Kubernetes   KubernetesConfig   `json:"kubernetes" mapstructure:"kubernetes"`
	Debug        DebugConfig        `json:"debug" mapstructure:"debug"`
	// RenewDaysBefore is how many days before its end date the daily job
	// renews a Bundle Instance that renews automatically.
	RenewDaysBefore int `json:"renew-days-before" mapstructure:"renew-days-before"`
}

// ValidateAPI validates what the api mode needs.
func (conf Config) ValidateAPI() error {
	if err := conf.Database.Validate(); err != nil {
		return err
	}
	if err := conf.Auth.Validate(); err != nil {
		return err
	}
	if err := conf.Internal.Validate(); err != nil {
		return err
	}
	return conf.UserRegistry.Validate()
}

// ValidateDailyJob validates what the daily-job mode needs: the database and
// when to renew.
func (conf Config) ValidateDailyJob() error {
	if conf.RenewDaysBefore < 0 {
		return errors.New("renew-days-before must not be negative")
	}
	return conf.Database.Validate()
}

var Loaded Config

func init() {
	// We have elected to not use AutomaticEnv() because of https://github.com/spf13/viper/issues/584
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))

	viper.BindEnv("database.host")
	viper.BindEnv("database.port")
	viper.BindEnv("database.user")
	viper.BindEnv("database.password")
	viper.BindEnv("database.database")
	viper.SetDefault("database.port", 3306)
	viper.SetDefault("database.database", "subscriptions")

	viper.BindEnv("auth.use-token-rsa-public-key-path")

	viper.BindEnv("user-registry.base-url")
	viper.SetDefault("user-registry.base-url", "http://cloud-user-registry:8081")
	viper.BindEnv("user-registry.public-base-url")
	viper.SetDefault("user-registry.public-base-url", "http://cloud-user-registry:8080")
	viper.BindEnv("user-registry.service-account-token-path")

	viper.BindEnv("logging.stdout")
	viper.SetDefault("logging.stdout", true)
	viper.BindEnv("logging.http.url")

	viper.BindEnv("port")
	viper.SetDefault("port", 8080)
	viper.BindEnv("internal-port")
	viper.SetDefault("internal-port", 8081)

	viper.BindEnv("internal.token-audience")
	viper.SetDefault("internal.token-audience", "humi-subscription-service-internal")

	viper.BindEnv("kubernetes.apiserver-proxy-url")

	viper.BindEnv("renew-days-before")
	viper.SetDefault("renew-days-before", 3)

	// Local-development-only override. Never set this in a real deployment --
	// see DebugConfig.
	viper.BindEnv("debug.namespace")

	err := viper.Unmarshal(&Loaded)
	if err != nil {
		logging.Error(err.Error(), context.TODO())
		os.Exit(1)
	}
}
