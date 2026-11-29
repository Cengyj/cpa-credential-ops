//go:build ignore

// Verify release installation through the unchanged public CPA plugin-store SDK.
// The injected transport serves only in-memory fixtures and never opens a socket.
package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/MoeForge/moego/json"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginstore"
)

const packageID = "credential-ops"
const repository = "https://github.com/Cengyj/cpa-credential-ops"

type packageManifest struct {
	ID        string            `json:"plugin_id"`
	Version   string            `json:"plugin_version"`
	Platform  string            `json:"platform"`
	Arch      string            `json:"arch"`
	Checksums map[string]string `json:"checksums"`
}

type fixtureTransport struct {
	bodies map[string][]byte
	calls  int
}

func (f *fixtureTransport) Do(req *http.Request) (*http.Response, error) {
	body, ok := f.bodies[req.URL.String()]
	if !ok || req.Method != http.MethodGet {
		return nil, fmt.Errorf("unexpected offline fixture request")
	}
	f.calls++
	return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
		Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: req}, nil
}

func checksum(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func installFixture(directory, id, version, arch, archiveName string, archive, sums []byte) (pluginstore.InstallResult, int, error) {
	base := "https://artifacts.example.test/"
	release := pluginstore.Release{TagName: "v" + version, Assets: []pluginstore.ReleaseAsset{
		{Name: archiveName, BrowserDownloadURL: base + archiveName},
		{Name: "checksums.txt", BrowserDownloadURL: base + "checksums.txt"},
	}}
	metadata, err := json.Marshal(release)
	if err != nil {
		return pluginstore.InstallResult{}, 0, err
	}
	transport := &fixtureTransport{bodies: map[string][]byte{
		"https://api.github.com/repos/Cengyj/cpa-credential-ops/releases/tags/v" + version: metadata,
		base + archiveName: archive, base + "checksums.txt": sums,
	}}
	client := pluginstore.NewClient(transport, "")
	result, err := client.InstallVersion(context.Background(), pluginstore.Plugin{
		ID: id, Name: "Credential Ops", Description: "Offline package verification",
		Author: "Cengyj", Version: version, Repository: repository,
	}, "v"+version, version, pluginstore.InstallOptions{PluginsDir: directory, GOOS: "linux", GOARCH: arch})
	return result, transport.calls, err
}

func verify(directory string) (report map[string]any, resultErr error) {
	raw, err := os.ReadFile(filepath.Join(directory, "build-manifest.json"))
	if err != nil {
		return nil, err
	}
	var manifest packageManifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return nil, err
	}
	if manifest.ID != packageID || manifest.Platform != "linux" || (manifest.Arch != "amd64" && manifest.Arch != "arm64") ||
		!regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`).MatchString(manifest.Version) {
		return nil, fmt.Errorf("expected a credential-ops Linux amd64 or arm64 build manifest with a release version")
	}
	archiveName := packageID + "_" + manifest.Version + "_linux_" + manifest.Arch + ".zip"
	archive, err := os.ReadFile(filepath.Join(directory, archiveName))
	if err != nil {
		return nil, err
	}
	library, err := os.ReadFile(filepath.Join(directory, packageID+".so"))
	if err != nil {
		return nil, err
	}
	if checksum(archive) != manifest.Checksums[archiveName] || checksum(library) != manifest.Checksums[packageID+".so"] {
		return nil, fmt.Errorf("package files differ from build-manifest checksums")
	}
	sums, err := os.ReadFile(filepath.Join(directory, "checksums.txt"))
	if err != nil {
		return nil, err
	}
	temporary, err := os.MkdirTemp("", "credential-ops-package-install-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := os.RemoveAll(temporary); err != nil {
			resultErr = errors.Join(resultErr, fmt.Errorf("remove temporary installation: %w", err))
		}
	}()
	result, calls, err := installFixture(filepath.Join(temporary, "valid"), packageID, manifest.Version, manifest.Arch, archiveName, archive, sums)
	if err != nil {
		return nil, fmt.Errorf("standard release installation: %w", err)
	}
	expectedName := packageID + "-v" + manifest.Version + ".so"
	expectedPath := filepath.Join(temporary, "valid", "linux", manifest.Arch, expectedName)
	if result.ID != packageID || result.Version != manifest.Version || result.Path != expectedPath ||
		result.InstallType != pluginstore.InstallTypeGitHubRelease || result.ReleaseTag != "v"+manifest.Version || calls != 3 {
		return nil, fmt.Errorf("unexpected official store installation result")
	}
	installed, err := os.ReadFile(expectedPath)
	if err != nil || !bytes.Equal(installed, library) {
		return nil, fmt.Errorf("official store did not install the exact package library")
	}
	_, _, err = installFixture(filepath.Join(temporary, "wrong-id"), "other-plugin", manifest.Version, manifest.Arch, archiveName, archive, sums)
	if err == nil || !strings.Contains(err.Error(), "release asset other-plugin_") {
		return nil, fmt.Errorf("official store did not reject a mismatched plugin ID")
	}
	var invalid bytes.Buffer
	writer := zip.NewWriter(&invalid)
	entry, err := writer.Create("other-plugin.so")
	if err != nil {
		return nil, err
	}
	if _, err = entry.Write(library); err != nil {
		return nil, err
	}
	if err = writer.Close(); err != nil {
		return nil, err
	}
	invalidSums := []byte(checksum(invalid.Bytes()) + "  " + archiveName + "\n")
	_, _, err = installFixture(filepath.Join(temporary, "wrong-library"), packageID, manifest.Version, manifest.Arch, archiveName, invalid.Bytes(), invalidSums)
	if err == nil || !strings.Contains(err.Error(), "dynamic library filename must be") {
		return nil, fmt.Errorf("official store did not reject a mismatched library filename")
	}
	return map[string]any{
		"status": "passed", "plugin_id": packageID, "plugin_version": manifest.Version,
		"platform": "linux", "arch": manifest.Arch, "archive": archiveName,
		"archive_sha256": checksum(archive), "library_sha256": checksum(installed),
		"installed_relative_path": filepath.ToSlash(filepath.Join("linux", manifest.Arch, expectedName)),
		"install_type":            result.InstallType, "fixture_requests": calls, "network_requests": 0,
		"wrong_plugin_id_rejected": true, "wrong_library_name_rejected": true,
	}, nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run scripts/verify_standard_package.go PACKAGE_DIRECTORY")
		os.Exit(2)
	}
	report, err := verify(os.Args[1])
	if err == nil {
		err = json.NewEncoder(os.Stdout).Encode(report)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
