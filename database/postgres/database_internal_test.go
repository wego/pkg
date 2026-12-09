package postgres

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"log/slog"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const baseConfigYAML = `test:
  host: db.example.internal
  port: 5432
  username: app
  password: "p@ss/word"
  database: payments-test
  max_open_conns: 10
  max_idle_conns: 5
  conn_max_life_time_minutes: 60
`

func writeConfig(t *testing.T, extra string) string {
	t.Helper()
	viper.Set("env", "test")
	t.Cleanup(func() { viper.Set("env", nil) })

	path := filepath.Join(t.TempDir(), "database.yml")
	require.NoError(t, os.WriteFile(path, []byte(baseConfigYAML+extra), 0o600))
	return path
}

func TestReadConfig_SSLOptions(t *testing.T) {
	tests := []struct {
		name        string
		extra       string
		wantMode    string
		wantRootCrt string
		wantErr     string
	}{
		{
			name: "unset keeps the plaintext default",
		},
		{
			name:     "explicit disable",
			extra:    "  sslmode: disable\n",
			wantMode: "disable",
		},
		{
			name:     "require without root cert",
			extra:    "  sslmode: require\n",
			wantMode: "require",
		},
		{
			name:        "verify-full with root cert",
			extra:       "  sslmode: verify-full\n  sslrootcert: /etc/ssl/certs/rds-global-bundle.pem\n",
			wantMode:    "verify-full",
			wantRootCrt: "/etc/ssl/certs/rds-global-bundle.pem",
		},
		{
			name:        "verify-ca with root cert",
			extra:       "  sslmode: verify-ca\n  sslrootcert: /etc/ssl/certs/rds-global-bundle.pem\n",
			wantMode:    "verify-ca",
			wantRootCrt: "/etc/ssl/certs/rds-global-bundle.pem",
		},
		{
			name:        "verify-full with the system pool",
			extra:       "  sslmode: verify-full\n  sslrootcert: system\n",
			wantMode:    "verify-full",
			wantRootCrt: "system",
		},
		{
			name:    "unknown sslmode",
			extra:   "  sslmode: on\n",
			wantErr: `invalid sslmode "on"`,
		},
		{
			name:    "sslmode is case sensitive like libpq",
			extra:   "  sslmode: VERIFY-FULL\n  sslrootcert: /ca.pem\n",
			wantErr: `invalid sslmode "VERIFY-FULL"`,
		},
		{
			name:    "verify-full needs a root cert",
			extra:   "  sslmode: verify-full\n",
			wantErr: `sslmode "verify-full" requires sslrootcert`,
		},
		{
			name:    "verify-ca needs a root cert",
			extra:   "  sslmode: verify-ca\n",
			wantErr: `sslmode "verify-ca" requires sslrootcert`,
		},
		{
			name:        "require with root cert",
			extra:       "  sslmode: require\n  sslrootcert: /etc/ssl/certs/rds-global-bundle.pem\n",
			wantMode:    "require",
			wantRootCrt: "/etc/ssl/certs/rds-global-bundle.pem",
		},
		{
			// pgx reads sslrootcert before sslmode, and "system" switches
			// it to verify-full, so the plaintext warning would be wrong.
			name:    "a root cert with sslmode unset",
			extra:   "  sslrootcert: system\n",
			wantErr: `sslrootcert needs sslmode require, verify-ca or verify-full, got sslmode ""`,
		},
		{
			// pgx reads the CA file even for disable, so a missing file
			// would fail every connection.
			name:    "a root cert with disable",
			extra:   "  sslmode: disable\n  sslrootcert: /ca.pem\n",
			wantErr: `sslrootcert needs sslmode require, verify-ca or verify-full, got sslmode "disable"`,
		},
		{
			name:    "a root cert with prefer",
			extra:   "  sslmode: prefer\n  sslrootcert: /ca.pem\n",
			wantErr: `sslrootcert needs sslmode require, verify-ca or verify-full, got sslmode "prefer"`,
		},
		{
			name:    "a root cert with allow",
			extra:   "  sslmode: allow\n  sslrootcert: /ca.pem\n",
			wantErr: `sslrootcert needs sslmode require, verify-ca or verify-full, got sslmode "allow"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := readConfig(writeConfig(t, tt.extra))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantMode, c.SSLMode)
			assert.Equal(t, tt.wantRootCrt, c.SSLRootCert)
		})
	}
}

func TestConfigDSN(t *testing.T) {
	base := config{
		Host:     "db.example.internal",
		Port:     5432,
		Username: "app",
		Password: "p@ss/word",
		Database: "payments-test",
	}

	t.Run("default is byte-identical to the previous hard-coded DSN", func(t *testing.T) {
		c := base
		assert.Equal(t,
			"postgres://app:p%40ss%2Fword@db.example.internal:5432/payments-test?sslmode=disable",
			c.dsn())
	})

	t.Run("sslmode is passed through", func(t *testing.T) {
		c := base
		c.SSLMode = "require"
		assert.Equal(t,
			"postgres://app:p%40ss%2Fword@db.example.internal:5432/payments-test?sslmode=require",
			c.dsn())
	})

	t.Run("sslrootcert is query-escaped", func(t *testing.T) {
		c := base
		c.SSLMode = "verify-full"
		c.SSLRootCert = "/etc/ssl/certs/rds bundle&x.pem"
		assert.Equal(t,
			"postgres://app:p%40ss%2Fword@db.example.internal:5432/payments-test"+
				"?sslmode=verify-full&sslrootcert=%2Fetc%2Fssl%2Fcerts%2Frds%20bundle%26x.pem",
			c.dsn())
	})
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestWarnIfPlaintextDefault(t *testing.T) {
	t.Run("warns when sslmode is not set", func(t *testing.T) {
		buf := captureSlog(t)
		c := &config{Host: "db.example.internal", Database: "payments-test", Password: "secret-pw"}

		warnIfPlaintextDefault(c)

		out := buf.String()
		assert.Contains(t, out, "level=WARN")
		assert.Contains(t, out, "sslmode")
		assert.Contains(t, out, "db.example.internal")
		assert.NotContains(t, out, "secret-pw")
	})

	for _, mode := range []string{"disable", "require", "verify-full"} {
		t.Run("silent when sslmode is "+mode, func(t *testing.T) {
			buf := captureSlog(t)
			warnIfPlaintextDefault(&config{SSLMode: mode})
			assert.Empty(t, buf.String())
		})
	}
}

func writeTestCA(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)

	path := filepath.Join(t.TempDir(), "ca bundle.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return path
}

// TestConfigDSN_ParsedByPgx checks pgx turns the DSN into the TLS setup each
// mode promises, so the options reach the driver and are not just in the URL.
func TestConfigDSN_ParsedByPgx(t *testing.T) {
	base := config{Host: "db.example.internal", Port: 5432, Username: "app", Password: "pw", Database: "payments"}

	t.Run("default has no TLS", func(t *testing.T) {
		c := base
		pc, err := pgconn.ParseConfig(c.dsn())
		require.NoError(t, err)
		assert.Nil(t, pc.TLSConfig)
		assert.Empty(t, pc.Fallbacks)
	})

	t.Run("verify-full verifies the CA and the host name", func(t *testing.T) {
		c := base
		c.SSLMode = sslModeVerifyFull
		c.SSLRootCert = writeTestCA(t)

		pc, err := pgconn.ParseConfig(c.dsn())
		require.NoError(t, err)
		require.NotNil(t, pc.TLSConfig)
		assert.False(t, pc.TLSConfig.InsecureSkipVerify)
		assert.Equal(t, "db.example.internal", pc.TLSConfig.ServerName)
		assert.NotNil(t, pc.TLSConfig.RootCAs)
		assert.Empty(t, pc.Fallbacks, "verify-full must not fall back to plaintext")
	})

	t.Run("require encrypts without a plaintext fallback", func(t *testing.T) {
		c := base
		c.SSLMode = sslModeRequire

		pc, err := pgconn.ParseConfig(c.dsn())
		require.NoError(t, err)
		require.NotNil(t, pc.TLSConfig)
		assert.Empty(t, pc.Fallbacks)
	})
}
