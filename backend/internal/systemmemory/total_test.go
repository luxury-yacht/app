package systemmemory

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// The bounds catch a wrong unit: every computer that runs the app has between 1 GiB and
// 64 TiB.
func TestTotalIsInBytes(t *testing.T) {
	bytes, err := Total()
	require.NoError(t, err)
	require.Greater(t, bytes, uint64(1<<30))
	require.Less(t, bytes, uint64(64<<40))
}
