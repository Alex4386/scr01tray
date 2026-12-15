//go:build companion

package companion

import (
	"encoding/hex"
	"os"
	"testing"
)

// SCR01_TEST_APKS="debug.apk:release.apk" checks real APKs signed with two keys.
func TestAPKSigner(t *testing.T) {
	if _, err := apkSigner("apksig.go"); err == nil {
		t.Fatal("a Go file read as a signed APK")
	}
	pair := os.Getenv("SCR01_TEST_APKS")
	if pair == "" {
		t.Skip("SCR01_TEST_APKS not set")
	}
	var paths [2]string
	for i, part := range splitPair(pair) {
		paths[i] = part
	}
	a, err := apkSigner(paths[0])
	if err != nil {
		t.Fatal(err)
	}
	b, err := apkSigner(paths[1])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s\n%s", hex.EncodeToString(a[:]), hex.EncodeToString(b[:]))
	if a == b {
		t.Fatal("two keys read as one")
	}
	again, _ := apkSigner(paths[0])
	if again != a {
		t.Fatal("not stable")
	}
}

func splitPair(s string) []string {
	for i := range len(s) {
		if s[i] == ':' {
			return []string{s[:i], s[i+1:]}
		}
	}
	return []string{s, s}
}
