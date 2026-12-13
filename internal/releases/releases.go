// Package releases lists the companion's builds on GitHub and downloads one: the
// releases and pre-releases that carry scr01tray-companion-<tag>.apk (release.yml), the
// same files Alex4386/fdroid-repo indexes.
package releases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	pb "github.com/Alex4386/scr01tray/proto/scr01v1"
)

// The companion's file in a release: scr01tray-companion-v1.2.0.apk.
const (
	assetPrefix = "scr01tray-companion-"
	assetSuffix = ".apk"
)

// API is the repository's releases endpoint; tests point it elsewhere.
var API = "https://api.github.com/repos/Alex4386/scr01tray/releases"

// maxDownload bounds an APK download.
const maxDownload = 128 << 20

var client = &http.Client{Timeout: 5 * time.Minute}

type githubRelease struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Body        string    `json:"body"`
	HTMLURL     string    `json:"html_url"`
	Assets      []struct {
		Name   string `json:"name"`
		URL    string `json:"browser_download_url"`
		Size   int64  `json:"size"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

// List returns the releases with the companion, newest first. Pre-releases are
// marked; the caller shows them or not.
func List(ctx context.Context) ([]*pb.CompanionRelease, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, API+"?per_page=30", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "SCR01Tray")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub answered %s", response.Status)
	}
	var found []githubRelease
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&found); err != nil {
		return nil, err
	}
	var list []*pb.CompanionRelease
	for _, r := range found {
		if r.Draft {
			continue
		}
		for _, a := range r.Assets {
			if !strings.HasPrefix(a.Name, assetPrefix) || !strings.HasSuffix(a.Name, assetSuffix) {
				continue
			}
			notes := strings.TrimSpace(r.Body)
			if len(notes) > 2000 {
				notes = notes[:2000] + "…"
			}
			list = append(list, &pb.CompanionRelease{
				Version:     strings.TrimPrefix(r.TagName, "v"),
				Prerelease:  r.Prerelease,
				PublishedMs: r.PublishedAt.UnixMilli(),
				ApkUrl:      a.URL,
				Size:        a.Size,
				Sha256:      strings.TrimPrefix(a.Digest, "sha256:"),
				Notes:       notes,
				PageUrl:     r.HTMLURL,
			})
		}
	}
	return list, nil
}

// Download fetches a release's APK to a temporary file and checks its SHA-256,
// when GitHub gave one. Only GitHub's own addresses are fetched.
func Download(ctx context.Context, apkURL, sha string) (string, error) {
	u, err := url.Parse(apkURL)
	if err != nil || u.Scheme != "https" || !trusted(u.Host) {
		return "", errors.New("not a GitHub release download")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, apkURL, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "SCR01Tray")
	response, err := client.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered %s", response.Status)
	}
	file, err := os.CreateTemp("", "SCR01TrayCompanion-*.apk")
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, maxDownload+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	switch {
	case err != nil:
	case n > maxDownload:
		err = errors.New("the download is too large")
	case sha != "" && !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), sha):
		err = errors.New("the download does not match its checksum")
	}
	if err != nil {
		_ = os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// trusted is GitHub, where release assets are served from (after redirects too).
var trusted = func(host string) bool {
	return host == "github.com" || strings.HasSuffix(host, ".githubusercontent.com")
}

func init() {
	// Redirects stay on GitHub.
	client.CheckRedirect = func(request *http.Request, via []*http.Request) error {
		if len(via) > 5 || !trusted(request.URL.Hostname()) {
			return errors.New("redirected away from GitHub")
		}
		return nil
	}
}
