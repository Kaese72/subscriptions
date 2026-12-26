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

// AuthConfig configures the two kinds of callers of the api mode:
//   - users, with a use token issued by cloud-user-registry, verified with
//     UseTokenRSAPublicKeyPath
//   - other cloud services calling the internal listener, with one of
//     ServiceTokens (comma-separated, so a token can be rotated by adding the
//     new one before removing the old one)
type AuthConfig struct {
	UseTokenRSAPublicKeyPath string `json:"use-token-rsa-public-key-path" mapstructure:"use-token-rsa-public-key-path"`
	ServiceTokens            string `json:"service-tokens" mapstructure:"service-tokens"`
}

func (conf AuthConfig) Validate() error {
	if conf.UseTokenRSAPublicKeyPath == "" {
		return errors.New("must supply auth use-token-rsa-public-key-path")
	}
	if conf.ServiceTokens == "" {
		return errors.New("must supply auth service-tokens")
	}
	return nil
}

// UserRegistryConfig points at cloud-user-registry. BaseURL is its internal
// listener (membership and platform admin checks, with ServiceToken, which
// must be one of that service's auth service-tokens). PublicBaseURL is its
// public listener, used to read whether a user is an admin of their current
// Group with the user's own token; see the README's "Group admins".
type UserRegistryConfig struct {
	BaseURL       string `json:"base-url" mapstructure:"base-url"`
	PublicBaseURL string `json:"public-base-url" mapstructure:"public-base-url"`
	ServiceToken  string `json:"service-token" mapstructure:"service-token"`
}

func (conf UserRegistryConfig) Validate() error {
	if conf.BaseURL == "" {
		return errors.New("must supply user-registry base-url")
	}
	if conf.PublicBaseURL == "" {
		return errors.New("must supply user-registry public-base-url")
	}
	if conf.ServiceToken == "" {
		return errors.New("must supply user-registry service-token")
	}
	return nil
}

type Config struct {
	Database     DatabaseConfig     `json:"database" mapstructure:"database"`
	Auth         AuthConfig         `json:"auth" mapstructure:"auth"`
	UserRegistry UserRegistryConfig `json:"user-registry" mapstructure:"user-registry"`
	Port         int                `json:"port" mapstructure:"port"`
	InternalPort int                `json:"internal-port" mapstructure:"internal-port"`
}

// ValidateAPI validates what the api mode needs.
func (conf Config) ValidateAPI() error {
	if err := conf.Database.Validate(); err != nil {
		return err
	}
	if err := conf.Auth.Validate(); err != nil {
		return err
	}
	return conf.UserRegistry.Validate()
}

// ValidateDailyJob validates what the daily-job mode needs: only the
// database.
func (conf Config) ValidateDailyJob() error {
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
	viper.BindEnv("auth.service-tokens")

	viper.BindEnv("user-registry.base-url")
	viper.SetDefault("user-registry.base-url", "http://cloud-user-registry:8081")
	viper.BindEnv("user-registry.public-base-url")
	viper.SetDefault("user-registry.public-base-url", "http://cloud-user-registry:8080")
	viper.BindEnv("user-registry.service-token")

	viper.BindEnv("logging.stdout")
	viper.SetDefault("logging.stdout", true)
	viper.BindEnv("logging.http.url")

	viper.BindEnv("port")
	viper.SetDefault("port", 8080)
	viper.BindEnv("internal-port")
	viper.SetDefault("internal-port", 8081)

	err := viper.Unmarshal(&Loaded)
	if err != nil {
		logging.Error(err.Error(), context.TODO())
		os.Exit(1)
	}
}
