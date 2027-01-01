package internal

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPublicDependencyReleaseCredentials(t *testing.T) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	root := filepath.Join(filepath.Dir(file), "..")
	for _, path := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml", ".goreleaser.yml"} {
		t.Run(path, func(t *testing.T) {
			raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(path)))
			if err != nil {
				t.Fatal(err)
			}
			content := string(raw)
			for _, violation := range publicDependencyCredentialViolations(content) {
				t.Errorf("public Go dependency fetch must not use %s", violation)
			}
			var required []string
			switch path {
			case ".github/workflows/ci.yml":
				if strings.Contains(content, "secrets.") || strings.Contains(content, "gh release") || strings.Contains(content, "repository-dispatch") || strings.Contains(content, "goreleaser") || strings.Contains(content, "workflow_dispatch") || strings.Contains(content, "tags:") {
					t.Error("ordinary CI must not publish, dispatch, or use repository secrets")
				}
				required = []string{
					"push:\n    branches: [master]",
					"pull_request:\n    branches: [master]",
					"permissions:\n  contents: read",
					"persist-credentials: false",
					"GOTOOLCHAIN: local",
					"go-version: '1.27.5'",
					"node-version: '24.24.0'",
					"package-manager-cache: false",
					"npm ci --prefix ui --no-audit --no-fund",
					"npm run build --prefix ui",
					"cp -r ui/dist internal/ui_dist",
					"go build ./...",
					"go test ./... -race -count=1",
				}
			case ".github/workflows/release.yml":
				if strings.Count(content, "persist-credentials: false") != 1 || strings.Count(content, "secrets.GITHUB_TOKEN") != 3 {
					t.Error("release checkout or scoped release-token uses changed")
				}
				required = []string{
					"contents: write",
					"fetch-depth: 0",
					"go-version-file: go.mod",
					"GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
					"WFCTL_VERSION: v0.80.17",
					"gh release download",
					"sha256sum -c -",
					"plugin validate-contract --for-publish",
					"npm ci --prefix ui",
					"npm run build --prefix ui",
					"args: release --clean",
					"GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
					"Verify archive manifests match source (post-build)",
					"plugin verify-capabilities --binary",
					"--release-dir . .",
					"gh release edit",
					"needs: release",
					"token: ${{ secrets.repo_dispatch_token }}",
					"event-type: plugin-release",
				}
			case ".goreleaser.yml":
				required = []string{
					"go mod tidy",
					"CGO_ENABLED=0",
					"plugin.contracts.json",
					"plugin.json",
					"checksums.txt",
					"draft: true",
				}
			}
			for _, want := range required {
				if !strings.Contains(content, want) {
					t.Errorf("existing release contract missing %q", want)
				}
			}
		})
	}
}

func TestPublicDependencyCredentialViolations(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		want    int
	}{
		{"public", "run: go mod tidy", 0},
		{"scoped-public-asset", "GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}", 0},
		{"scoped-publish", "GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}", 0},
		{"private", "GOPRIVATE: github.com/GoCodeAlone/*", 1},
		{"sumdb", "GONOSUMDB: github.com/GoCodeAlone/*", 1},
		{"sumcheck", "GONOSUMCHECK: github.com/GoCodeAlone/*", 1},
		{"proxy", "GONOPROXY: github.com/GoCodeAlone/*", 1},
		{"global-rewrite", "git config --global url.credential.insteadOf https://github.com/", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(publicDependencyCredentialViolations(tc.content)); got != tc.want {
				t.Fatalf("violations = %d, want %d", got, tc.want)
			}
		})
	}
}

func publicDependencyCredentialViolations(content string) []string {
	content = strings.ToLower(content)
	var violations []string
	for _, name := range []string{"goprivate", "gonosumdb", "gonosumcheck", "gonoproxy", "insteadof"} {
		if strings.Contains(content, name) {
			violations = append(violations, name)
		}
	}
	return violations
}
