package postgres_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wego/pkg/database/postgres"
)

func TestNewConnection_RejectsInvalidSSLConfigBeforeConnecting(t *testing.T) {
	viper.Set("env", "test")
	t.Cleanup(func() { viper.Set("env", nil) })

	tests := []struct {
		name    string
		extra   string
		wantErr string
	}{
		{name: "unknown sslmode", extra: "  sslmode: strict\n", wantErr: `invalid sslmode "strict"`},
		{name: "verify-full without root cert", extra: "  sslmode: verify-full\n", wantErr: `sslmode "verify-full" requires sslrootcert`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "database.yml")
			cfg := "test:\n  host: 127.0.0.1\n  port: 1\n  username: u\n  password: p\n  database: d\n" + tt.extra
			require.NoError(t, os.WriteFile(path, []byte(cfg), 0o600))

			db, err := postgres.NewConnection(path)

			assert.Nil(t, db)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot load config for DB")
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}
