package postgres

import (
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/spf13/viper"
	"github.com/wego/pkg/common"
	sqlTrace "gopkg.in/DataDog/dd-trace-go.v1/contrib/database/sql"
	gormTrace "gopkg.in/DataDog/dd-trace-go.v1/contrib/gorm.io/gorm.v1"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type config struct {
	Host                   string
	Port                   int
	Username               string
	Password               string
	Database               string
	MaxOpenConns           int `mapstructure:"max_open_conns"`
	MaxIdleConns           int `mapstructure:"max_idle_conns"`
	ConnMaxLifeTimeMinutes int `mapstructure:"conn_max_life_time_minutes"`
	// SSLMode is the libpq sslmode. Empty means sslmode=disable (plaintext).
	SSLMode string `mapstructure:"sslmode"`
	// SSLRootCert is the path to the PEM CA bundle that verifies the server
	// certificate, or "system" for the OS trust store. Required for
	// verify-ca and verify-full.
	SSLRootCert string `mapstructure:"sslrootcert"`
}

// libpq sslmode values. See https://www.postgresql.org/docs/current/libpq-ssl.html
const (
	sslModeDisable    = "disable"
	sslModeAllow      = "allow"
	sslModePrefer     = "prefer"
	sslModeRequire    = "require"
	sslModeVerifyCA   = "verify-ca"
	sslModeVerifyFull = "verify-full"

	// defaultSSLMode keeps the behavior of earlier versions, which always
	// connected with sslmode=disable.
	defaultSSLMode = sslModeDisable
)

// NewConnection : create new db instance
//
// The config file holds one section per env (viper key "env"). Besides host,
// port, username, password, database and the pool settings, a section may set:
//
//   - sslmode: one of disable, allow, prefer, require, verify-ca, verify-full.
//     Default disable (plaintext), which logs a warning.
//   - sslrootcert: path to the PEM CA bundle (or "system"). Required for
//     verify-ca and verify-full, and refused with disable, allow, prefer or
//     an unset sslmode.
func NewConnection(dbConfigFilePath string) (*gorm.DB, error) {
	config, err := readConfig(dbConfigFilePath)
	if err != nil {
		return nil, fmt.Errorf("cannot load config for DB: %w", err)
	}

	warnIfPlaintextDefault(config)
	connStr := config.dsn()
	sqlTrace.Register("pgx", &stdlib.Driver{}, sqlTrace.WithServiceName(viper.GetString("service_name")))
	sqlDB, err := sqlTrace.Open("pgx", connStr)
	if err != nil {
		return nil, err
	}
	sqlDB.SetMaxIdleConns(config.MaxIdleConns)
	sqlDB.SetMaxOpenConns(config.MaxOpenConns)
	sqlDB.SetConnMaxLifetime(time.Duration(config.ConnMaxLifeTimeMinutes) * time.Minute)

	db, err := gormTrace.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{
		Logger:  logger.Default.LogMode(logger.Silent),
		NowFunc: func() time.Time { return common.CurrentUTCTime() },
	})
	if err != nil {
		return nil, err
	}

	return db, nil
}

func readConfig(dbConfigFilePath string) (*config, error) {
	configReader := viper.New()
	configReader.SetConfigFile(dbConfigFilePath)

	if err := configReader.ReadInConfig(); err != nil {
		return nil, err
	}

	env := viper.GetString("env")
	var c config

	if err := configReader.Sub(env).Unmarshal(&c); err != nil {
		return nil, err
	}

	if err := c.validateSSL(); err != nil {
		return nil, err
	}

	return &c, nil
}

// validateSSL checks sslmode against the libpq set, requires a root
// certificate for the modes that verify the server certificate, and refuses a
// root certificate with a mode that does not use it. pgx reads sslrootcert
// before sslmode: "system" switches any mode to verify-full, and a CA path is
// read even for disable, so a missing file would fail every connection.
func (c *config) validateSSL() error {
	switch c.SSLMode {
	case "", sslModeDisable, sslModeAllow, sslModePrefer:
		if c.SSLRootCert != "" {
			return fmt.Errorf("sslrootcert needs sslmode %s, %s or %s, got sslmode %q",
				sslModeRequire, sslModeVerifyCA, sslModeVerifyFull, c.SSLMode)
		}
		return nil
	case sslModeRequire:
		return nil
	case sslModeVerifyCA, sslModeVerifyFull:
		if c.SSLRootCert == "" {
			return fmt.Errorf("sslmode %q requires sslrootcert", c.SSLMode)
		}
		return nil
	default:
		return fmt.Errorf("invalid sslmode %q: must be one of %s, %s, %s, %s, %s, %s", c.SSLMode,
			sslModeDisable, sslModeAllow, sslModePrefer, sslModeRequire, sslModeVerifyCA, sslModeVerifyFull)
	}
}

// dsn builds the pgx connection URL. With no SSL options set it is identical
// to the DSN earlier versions hard-coded.
func (c *config) dsn() string {
	sslMode := c.SSLMode
	if sslMode == "" {
		sslMode = defaultSSLMode
	}

	query := "sslmode=" + escapeQueryValue(sslMode)
	if c.SSLRootCert != "" {
		query += "&sslrootcert=" + escapeQueryValue(c.SSLRootCert)
	}

	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?%s",
		url.QueryEscape(c.Username), url.QueryEscape(c.Password), c.Host, c.Port, c.Database, query)
}

// escapeQueryValue percent-encodes a URI query value the way pgx decodes it:
// pgx follows libpq and keeps "+" literal, so a space must be "%20".
func escapeQueryValue(v string) string {
	return strings.ReplaceAll(url.QueryEscape(v), "+", "%20")
}

// warnIfPlaintextDefault logs a warning when sslmode is not configured, so
// consumers still on the plaintext default can be found before the default
// changes to verify-full.
func warnIfPlaintextDefault(c *config) {
	if c.SSLMode != "" {
		return
	}
	slog.Warn("postgres: sslmode not set, connecting without TLS (sslmode=disable); "+
		"set sslmode and sslrootcert in the database config",
		"host", c.Host, "database", c.Database)
}
