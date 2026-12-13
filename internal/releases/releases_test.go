package releases

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestListAndDownload(t *testing.T) {
	apk := []byte("apk bytes")
	sum := sha256.Sum256(apk)
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/apk" {
			_, _ = w.Write(apk)
			return
		}
		fmt.Fprintf(w, `[
		  {"tag_name":"v0.3.0-beta.1","prerelease":true,"published_at":"2026-12-01T00:00:00Z",
		   "assets":[{"name":"scr01tray-companion-v0.3.0-beta.1.apk","browser_download_url":"%[1]s/apk","size":9,"digest":"sha256:%[2]s"}]},
		  {"tag_name":"v0.2.0","published_at":"2026-11-01T00:00:00Z",
		   "assets":[{"name":"SCR01Tray_v0.2.0.dmg","browser_download_url":"%[1]s/dmg"},
		             {"name":"scr01tray-companion-v0.2.0.apk","browser_download_url":"%[1]s/apk","size":9}]},
		  {"tag_name":"v0.1.0","assets":[{"name":"SCR01Tray_v0.1.0.dmg"}]},
		  {"tag_name":"v0.4.0","draft":true,"assets":[{"name":"scr01tray-companion-v0.4.0.apk"}]}
		]`, server.URL, hex.EncodeToString(sum[:]))
	}))
	defer server.Close()
	API = server.URL + "/releases"
	client = server.Client()
	trusted = func(host string) bool { return strings.HasPrefix(server.URL, "https://"+host) }

	list, err := List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Version != "0.3.0-beta.1" || !list[0].Prerelease || list[1].Version != "0.2.0" || list[1].Prerelease {
		t.Fatalf("list: %v", list)
	}

	path, err := Download(t.Context(), list[0].ApkUrl, list[0].Sha256)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	if data, _ := os.ReadFile(path); string(data) != string(apk) {
		t.Fatalf("downloaded %q", data)
	}
	if _, err := Download(t.Context(), list[0].ApkUrl, strings.Repeat("0", 64)); err == nil {
		t.Fatal("a wrong checksum was accepted")
	}
	if _, err := Download(t.Context(), "https://example.com/apk", ""); err == nil {
		t.Fatal("a download off GitHub was accepted")
	}
}
