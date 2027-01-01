//go:build linux

package workflowplugininfra_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseNativeArtifactSelection(t *testing.T) {
	data, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "      - name: Verify capabilities\n        run: |\n"
	if strings.Count(string(data), marker) != 1 {
		t.Fatal("expected one actual capability-check shell block")
	}
	_, after, _ := strings.Cut(string(data), marker)
	var body []string
	for _, line := range strings.Split(after, "\n") {
		if !strings.HasPrefix(line, "          ") {
			break
		}
		body = append(body, strings.TrimPrefix(line, "          "))
	}
	run := strings.Join(body, "\n")
	if run == "" || strings.Contains(run, "${{") {
		t.Fatal("missing or unsupported capability shell block")
	}
	findTool := func(name string) string {
		t.Helper()
		p, err := exec.LookPath(name)
		if err != nil {
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				t.Fatalf("required release fixture tool %s: %v", name, err)
			}
			t.Skipf("release fixture requires %s", name)
		}
		return p
	}
	bash, jq := findTool("bash"), findTool("jq")
	for _, name := range []string{"normal", "arm64", "zero", "duplicate", "missing-path", "missing-file", "nonexecutable", "wrong-plugin", "wrong-platform", "wrong-build", "symlink", "path-traversal", "missing-manifest", "wrong-manifest", "sentinel-manifest", "oversized-artifact-json", "linked-artifact-json", "oversized-manifest", "verifier-failure", "wrong-verifier", "missing-verifier", "shadow-verifier", "linked-verifier", "linked-verifier-directory", "nonexecutable-verifier"} {
		t.Run(name, func(t *testing.T) {
			work := t.TempDir()
			for _, dir := range []string{"bin", "dist", "wfctl-bin"} {
				if err := os.Mkdir(filepath.Join(work, dir), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(p, content string, mode os.FileMode) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(work, p), []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			machine, arch := "x86_64", "amd64"
			if name == "arm64" {
				machine, arch = "aarch64", "arm64"
			}
			write("bin/uname", "#!/bin/sh\ncase \"$1\" in -s) echo Linux;; -m) echo "+machine+";; *) exit 1;; esac\n", 0o700)
			verifier := "#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$TEST_RECEIPT\"\n"
			if name == "verifier-failure" {
				verifier += "exit 42\n"
			}
			// Replace only the production pin literal with the digest of the inert fixture.
			// The real shell, owned path check and SHA-256 verifier remain unchanged.
			const pinnedAMD64 = "51e3c6d5c12bf87a63eb813f2f8959dcb3a6dac463054e549bfc7a37dac609b8"
			const pinnedARM64 = "1e85e69f145d5b1286995eee153661efbb5190b5d7d27cc442613fd5d8f3768c"
			if strings.Count(run, pinnedAMD64) != 1 || strings.Count(run, pinnedARM64) != 1 {
				t.Fatal("native verifier must recheck both exact production pins")
			}
			pinned := pinnedAMD64
			if arch == "arm64" {
				pinned = pinnedARM64
			}
			fixtureRun := strings.Replace(run, pinned, fmt.Sprintf("%x", sha256.Sum256([]byte(verifier))), 1)
			write("bin/wfctl", "#!/bin/sh\n: > \"$SHADOW_RECEIPT\"\nexit 99\n", 0o700)
			if name == "wrong-verifier" {
				verifier += "# changed bytes\n"
			}
			switch name {
			case "missing-verifier":
			case "linked-verifier":
				write("wfctl-bin/real-wfctl", verifier, 0o700)
				if err := os.Symlink("real-wfctl", filepath.Join(work, "wfctl-bin", "wfctl")); err != nil {
					t.Fatal(err)
				}
			case "linked-verifier-directory":
				write("wfctl-bin/wfctl", verifier, 0o700)
				if err := os.Rename(filepath.Join(work, "wfctl-bin"), filepath.Join(work, "real-wfctl-bin")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("real-wfctl-bin", filepath.Join(work, "wfctl-bin")); err != nil {
					t.Fatal(err)
				}
			case "nonexecutable-verifier":
				write("wfctl-bin/wfctl", verifier, 0o600)
			default:
				write("wfctl-bin/wfctl", verifier, 0o700)
			}
			mode := os.FileMode(0o700)
			if name == "nonexecutable" {
				mode = 0o600
			}
			if name == "symlink" {
				write("dist/other", "inert artifact\n", 0o700)
				if err := os.Symlink("other", filepath.Join(work, "dist", "workflow-plugin-infra")); err != nil {
					t.Fatal(err)
				}
			} else if name != "missing-file" {
				write("dist/workflow-plugin-infra", "inert artifact\n", mode)
			}
			record := map[string]any{"type": "Binary", "internal_type": 4, "goos": "linux", "goarch": arch, "name": "workflow-plugin-infra", "path": "dist/workflow-plugin-infra", "extra": map[string]string{"ID": "workflow-plugin-infra"}}
			switch name {
			case "missing-path":
				delete(record, "path")
			case "wrong-plugin":
				record["name"] = "workflow-plugin-infra-helper"
			case "wrong-platform":
				record["goos"] = "darwin"
			case "path-traversal":
				record["path"] = "dist/../dist/workflow-plugin-infra"
			case "wrong-build":
				record["extra"] = map[string]string{"ID": "other-build"}
			}
			records := []map[string]any{record}
			if name == "zero" {
				records = []map[string]any{}
			} else if name == "duplicate" {
				records = append(records, record)
			}
			encoded, err := json.Marshal(records)
			if err != nil {
				t.Fatal(err)
			}
			if name == "oversized-artifact-json" {
				encoded = append(encoded, []byte(strings.Repeat(" ", 1048576))...)
			}
			if name == "linked-artifact-json" {
				write("dist/other.json", string(encoded), 0o600)
				if err := os.Symlink("other.json", filepath.Join(work, "dist", "artifacts.json")); err != nil {
					t.Fatal(err)
				}
			} else {
				write("dist/artifacts.json", string(encoded), 0o600)
			}
			version := "0.5.9"
			if name == "wrong-manifest" {
				version = "0.5.8"
			} else if name == "sentinel-manifest" {
				version = "0.0.0"
			}
			if name != "missing-manifest" {
				manifest := `{"name":"workflow-plugin-infra","version":"` + version + `"}`
				if name == "oversized-manifest" {
					manifest += strings.Repeat(" ", 1048576)
				}
				write("plugin.json", manifest, 0o600)
			}
			receipt := filepath.Join(work, "receipt")
			cmd := exec.Command(bash, "-c", fixtureRun)
			cmd.Dir = work
			cmd.Env = []string{"PATH=" + filepath.Join(work, "bin") + ":" + filepath.Dir(jq) + ":/usr/bin:/bin", "RUNNER_TEMP=" + work, "GITHUB_REF_NAME=v0.5.9", "TEST_RECEIPT=" + receipt, "SHADOW_RECEIPT=" + filepath.Join(work, "shadow-receipt")}
			output, runErr := cmd.CombinedOutput()
			got, receiptErr := os.ReadFile(receipt)
			if _, err := os.Stat(filepath.Join(work, "shadow-receipt")); !os.IsNotExist(err) {
				t.Fatalf("ambient verifier was used: %v", err)
			}
			if (name == "linked-verifier" || name == "linked-verifier-directory" || name == "nonexecutable-verifier") && strings.Contains(string(output), "wfctl: OK") {
				t.Fatalf("unsafe verifier reached successful hash check: %s", output)
			}
			switch name {
			case "normal", "arm64", "shadow-verifier":
				if runErr != nil || receiptErr != nil || string(got) != "plugin verify-capabilities --binary dist/workflow-plugin-infra .\n" {
					t.Fatalf("valid artifact invocation failed: err=%v receiptErr=%v got=%q output=%s", runErr, receiptErr, got, output)
				}
			case "verifier-failure":
				if runErr == nil || receiptErr != nil {
					t.Fatalf("verifier error not propagated: err=%v receiptErr=%v output=%s", runErr, receiptErr, output)
				}
			default:
				if runErr == nil || !os.IsNotExist(receiptErr) {
					t.Fatalf("invalid artifact reached verifier: err=%v receiptErr=%v output=%s", runErr, receiptErr, output)
				}
			}
		})
	}
}
