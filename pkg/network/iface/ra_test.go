package iface

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/sirupsen/logrus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newFakeConfDir creates <dir>/<ifName>/{accept_ra,accept_ra_defrtr,autoconf} with the given values.
func newFakeConfDir(t *testing.T, ifName string, values map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, ifName), 0o755))
	for name, value := range values {
		require.NoError(t, os.WriteFile(filepath.Join(dir, ifName, name), []byte(value+"\n"), 0o600))
	}
	return dir
}

func readSetting(t *testing.T, dir, ifName, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, ifName, name))
	require.NoError(t, err)
	return string(b)
}

func TestEnableIPv6RouterAdvertisements(t *testing.T) {
	// The interface name has a dot, as every <bridge>.<vid> sub-interface does.
	const ifName = "cnet-br.100"

	t.Run("applies the settings of an interface with kernel defaults", func(t *testing.T) {
		dir := newFakeConfDir(t, ifName, map[string]string{"accept_ra": "1", "accept_ra_defrtr": "1", "autoconf": "1"})

		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))

		assert.Equal(t, "2", readSetting(t, dir, ifName, "accept_ra"))
		assert.Equal(t, "0", readSetting(t, dir, ifName, "accept_ra_defrtr"))
		assert.Equal(t, "0", readSetting(t, dir, ifName, "autoconf"))
	})

	t.Run("is idempotent and does not rewrite matching values", func(t *testing.T) {
		dir := newFakeConfDir(t, ifName, map[string]string{"accept_ra": "2", "accept_ra_defrtr": "0", "autoconf": "0"})
		before, err := os.Stat(filepath.Join(dir, ifName, "accept_ra"))
		require.NoError(t, err)

		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))
		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))

		// Content is untouched: the trailing newline written by the fixture is still there.
		assert.Equal(t, "2\n", readSetting(t, dir, ifName, "accept_ra"))
		after, err := os.Stat(filepath.Join(dir, ifName, "accept_ra"))
		require.NoError(t, err)
		assert.Equal(t, before.ModTime(), after.ModTime())
	})

	t.Run("does not touch other interfaces", func(t *testing.T) {
		dir := newFakeConfDir(t, ifName, map[string]string{"accept_ra": "1", "accept_ra_defrtr": "1", "autoconf": "1"})
		other := "mgmt-br"
		require.NoError(t, os.MkdirAll(filepath.Join(dir, other), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, other, "accept_ra"), []byte("1\n"), 0o600))

		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))

		assert.Equal(t, "1\n", readSetting(t, dir, other, "accept_ra"))
	})

	t.Run("fails if the interface is missing", func(t *testing.T) {
		dir := t.TempDir()
		assert.Error(t, enableIPv6RouterAdvertisements(dir, ifName))
	})

	t.Run("rejects interface names that are not one path element", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"", ".", "..", "a/b", "../mgmt-br"} {
			assert.Error(t, enableIPv6RouterAdvertisements(dir, name), "name %q", name)
		}
	})

	t.Run("logs each changed setting once and nothing when all are in place", func(t *testing.T) {
		var out bytes.Buffer
		logrus.SetOutput(&out)
		t.Cleanup(func() { logrus.SetOutput(os.Stderr) })

		dir := newFakeConfDir(t, ifName, map[string]string{"accept_ra": "1", "accept_ra_defrtr": "1", "autoconf": "0"})

		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))
		logged := out.String()
		assert.Contains(t, logged, "accept_ra of interface cnet-br.100 from 1 to 2")
		assert.Contains(t, logged, "accept_ra_defrtr of interface cnet-br.100 from 1 to 0")
		assert.NotContains(t, logged, "autoconf", "autoconf was already 0")

		out.Reset()
		require.NoError(t, enableIPv6RouterAdvertisements(dir, ifName))
		assert.Empty(t, out.String(), "a second run changes nothing and must not log")
	})
}
