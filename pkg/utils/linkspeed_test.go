package utils

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGetLinkSpeed(t *testing.T) {
	dir := t.TempDir()
	orig := SysClassNetPath
	SysClassNetPath = dir
	t.Cleanup(func() { SysClassNetPath = orig })

	files := map[string]string{
		"eno1":    "25000\n",
		"eno2":    "-1\n",
		"eno3":    "4294967295\n",
		"eno4":    "not-a-number\n",
		"bond0":   "50000\n",
		"enp1s0":  "2500",
		"virtio0": "0\n",
	}
	for nic, content := range files {
		if err := os.MkdirAll(filepath.Join(dir, nic), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, nic, "speed"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	tests := map[string]int{
		"eno1":    25000,
		"eno2":    0,
		"eno3":    0,
		"eno4":    0,
		"bond0":   50000,
		"enp1s0":  2500,
		"virtio0": 0,
		"missing": 0,
	}
	for nic, expected := range tests {
		t.Run(nic, func(t *testing.T) {
			if got := GetLinkSpeed(nic); got != expected {
				t.Errorf("GetLinkSpeed(%q) = %d, want %d", nic, got, expected)
			}
		})
	}
}
