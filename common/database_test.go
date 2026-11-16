package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSQLiteDSNAddsConcurrencyDefaultsToBarePath(t *testing.T) {
	require.Equal(t, "custom.db?"+sqliteConcurrencyParams, sqliteDSN("custom.db"))
}

func TestSQLiteDSNPreservesExplicitQueryParameters(t *testing.T) {
	customDSN := "custom.db?_pragma=journal_mode(DELETE)&_busy_timeout=5000"
	require.Equal(t, customDSN, sqliteDSN(customDSN))
}
