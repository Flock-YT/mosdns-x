package tools

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestConvertedConsoleConfigIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	for _, key := range []string{"password", "password_hash"} {
		t.Run(key, func(t *testing.T) {
			dir := t.TempDir()
			input, output := filepath.Join(dir, "config.yaml"), filepath.Join(dir, "config.json")
			require.NoError(t, os.WriteFile(input, []byte("console:\n  "+key+": 'example-secret'\n"), 0600))
			require.NoError(t, convCfg(input, output))
			info, err := os.Stat(output)
			require.NoError(t, err)
			require.Zero(t, info.Mode().Perm()&0077)
			data, err := os.ReadFile(output)
			require.NoError(t, err)
			require.Contains(t, string(data), "example-secret")
		})
	}
}
