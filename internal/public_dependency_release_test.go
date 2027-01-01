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
				if strings.Count(content, "persist-credentials: false") != 1 || strings.Count(content, "secrets.GITHUB_TOKEN") != 2 {
					t.Error("release checkout or scoped release-token uses changed")
				}
				if strings.Contains(content, "gh release edit") || strings.Contains(content, "skipping verify-capabilities") || strings.Contains(content, "go-version-file:") {
					t.Error("tag workflow must stage only, enforce native verification and pin the owner compiler")
				}
				preflight := strings.Index(content, "qualify-release-draft.sh --preflight")
				build := strings.Index(content, "args: release --clean")
				postdraft := strings.Index(content, "qualify-release-draft.sh --postdraft")
				if preflight < 0 || build <= preflight || postdraft <= build {
					t.Error("release absence, draft build and exact custody must execute in order")
				}
				required = []string{
					"contents: write",
					"fetch-depth: 0",
					"GOTOOLCHAIN: local",
					"go-version: '1.27.5'",
					"node-version: '24.24.0'",
					"GH_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
					"WFCTL_VERSION: v0.80.17",
					"gh release download",
					"sha256sum -c --strict -",
					"plugin validate-contract --for-publish",
					"npm ci --prefix ui",
					"npm run build --prefix ui",
					"args: release --clean",
					"GITHUB_TOKEN: ${{ secrets.GITHUB_TOKEN }}",
					"Verify exact packaged archive custody",
					"plugin verify-capabilities --binary",
					"--release-dir . .",
					"expected exactly one native plugin",
					"bounded_tar 4096",
					"bounded_tar 16384",
					"timeout --signal=TERM --kill-after=5s 30s tar",
					"head -c \"$((local_size + 1))\"",
					"release archive member size/read refused",
					"version: '2.20.7'",
					"if-no-files-found: error",
					"types: [published]",
					".immutable == true",
					"github.event_name == 'release'",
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
					"prerelease: false",
					"git diff --exit-code -- go.mod go.sum",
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
		{"explicit-anonymous", "GOPRIVATE: ''\nGONOPROXY: 'none'\nGONOSUMDB: 'none'", 0},
		{"mixed-private", "GOPRIVATE: ''\nGOPRIVATE: github.com/GoCodeAlone/*", 1},
		{"mixed-proxy", "GONOPROXY: 'none'\nGONOPROXY: '*'", 1},
		{"mixed-checksum", "GONOSUMDB: 'none'\nGONOSUMDB: github.com/GoCodeAlone/*", 1},
		{"public-checksum-bypass", "GONOSUMDB: github.com/public/project", 1},
		{"mixed-global-rewrite", "GOPRIVATE: ''\ngit config --global url.credential.insteadOf https://github.com/", 1},
		{"noncanonical-private", "goprivate: ''", 1},
		{"assignment-not-policy", "run: export GOPRIVATE=''", 1},
		{"extra-line-content", "GONOSUMDB: 'none' # noncanonical", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(publicDependencyCredentialViolations(tc.content)); got != tc.want {
				t.Fatalf("violations = %d, want %d", got, tc.want)
			}
		})
	}
}

func publicDependencyCredentialViolations(content string) []string {
	// Exact canonical anonymous settings are not credential or checksum
	// bypasses. Every other occurrence remains subject to the existing guard.
	var inspected []string
	for _, line := range strings.Split(content, "\n") {
		switch strings.TrimSpace(line) {
		case "GOPRIVATE: ''", "GONOPROXY: 'none'", "GONOSUMDB: 'none'":
			continue
		default:
			inspected = append(inspected, line)
		}
	}
	content = strings.ToLower(strings.Join(inspected, "\n"))
	var violations []string
	for _, name := range []string{"goprivate", "gonosumdb", "gonosumcheck", "gonoproxy", "insteadof"} {
		if strings.Contains(content, name) {
			violations = append(violations, name)
		}
	}
	return violations
}
