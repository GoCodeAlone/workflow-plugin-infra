//go:build linux

package workflowplugininfra_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestReleaseArchiveCustody(t *testing.T) {
	config, err := os.ReadFile(".github/workflows/release.yml")
	if err != nil {
		t.Fatal(err)
	}
	const marker = "      - name: Verify exact packaged archive custody\n        run: |\n"
	if strings.Count(string(config), marker) != 1 {
		t.Fatal("expected the actual archive custody step")
	}
	_, after, _ := strings.Cut(string(config), marker)
	var body []string
	for _, line := range strings.Split(after, "\n") {
		if !strings.HasPrefix(line, "          ") {
			break
		}
		body = append(body, strings.TrimPrefix(line, "          "))
	}
	run := strings.Join(body, "\n")
	if run == "" || strings.Contains(run, "${{") {
		t.Fatal("missing or unsupported archive shell block")
	}
	for _, tool := range []string{"bash", "git", "jq", "tar", "sha256sum", "realpath", "sort", "sed", "timeout", "head", "wc"} {
		if _, err := exec.LookPath(tool); err != nil {
			if os.Getenv("GITHUB_ACTIONS") == "true" {
				t.Fatalf("required release fixture tool %s: %v", tool, err)
			}
			t.Skipf("release fixture requires %s", tool)
		}
	}
	const id = "workflow-plugin-infra"
	const tag = "v1.2.3"
	for _, tc := range []string{"exact", "missing-platform", "duplicate-platform", "wrong-source", "wrong-stamp", "wrong-filename-stamp", "missing-member", "duplicate-member", "link-member", "wrong-member-bytes", "wrong-binary-bytes", "wrong-build-id", "noncanonical-binary", "oversized-archive", "malformed-gzip", "concatenated-extra-member", "many-members", "high-ratio-member", "tar-timeout", "verbose-overflow", "oversized-artifact-json", "oversized-metadata-json"} {
		t.Run(tc, func(t *testing.T) {
			work := t.TempDir()
			env := []string{"PATH=" + filepath.Join(work, "bin") + ":" + os.Getenv("PATH"), "RUNNER_TEMP=" + work, "HOME=" + work, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
			write := func(path, content string, mode os.FileMode) {
				t.Helper()
				p := filepath.Join(work, filepath.FromSlash(path))
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(content), mode); err != nil {
					t.Fatal(err)
				}
			}
			if tc == "tar-timeout" || tc == "verbose-overflow" {
				// Deterministic transport controls: exercise the actual closed
				// shell's handling of GNU timeout status and oversized output,
				// not a claim that a real 30-second deadline elapsed.
				timeoutTool, err := exec.LookPath("timeout")
				if err != nil {
					t.Fatal(err)
				}
				wrapper := "#!/bin/sh\n" +
					"[ \"$1\" = --signal=TERM ] && [ \"$2\" = --kill-after=5s ] && [ \"$3\" = 30s ] && [ \"$4\" = tar ] || exit 90\n" +
					"printf '%s\\n' \"$*\" >> \"$TIMEOUT_RECEIPT\"\n"
				if tc == "tar-timeout" {
					wrapper += "exit 124\n"
				} else {
					wrapper += "case \" $* \" in *' --verbose '*) head -c 20000 /dev/zero | tr '\\000' x; exit 0;; esac\n" +
						"exec \"$REAL_TIMEOUT\" \"$@\"\n"
				}
				write("bin/timeout", wrapper, 0o700)
				env = append(env, "REAL_TIMEOUT="+timeoutTool, "TIMEOUT_RECEIPT="+filepath.Join(work, "timeout.receipt"))
			}
			git := func(args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir, cmd.Env = work, env
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("fixture git %v: %v %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			manifest := "{\"name\": \"" + id + "\", \"version\": \"0.0.0\", \"downloads\": [{\"url\": \"https://example.invalid/releases/download/v0.0.0/workflow-plugin-infra_0.0.0_linux_amd64.tar.gz\"}]}\n"
			stamp := strings.ReplaceAll(manifest, "0.0.0", "1.2.3")
			// The production stamp operates on an individual version line;
			// keep the real manifest layout in this fixture.
			manifest = strings.ReplaceAll(manifest, ", \"", ",\n  \"")
			stamp = strings.ReplaceAll(stamp, ", \"", ",\n  \"")
			write("plugin.json", manifest, 0o600)
			write("plugin.contracts.json", "{}\n", 0o600)
			git("init", "-q")
			git("add", "plugin.json", "plugin.contracts.json")
			git("-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "synthetic fixture")
			commit := git("rev-parse", "HEAD")
			if tc == "wrong-stamp" {
				stamp = strings.ReplaceAll(stamp, "1.2.3", "9.9.9")
			}
			if tc == "wrong-filename-stamp" {
				stamp = strings.ReplaceAll(stamp, "workflow-plugin-infra_1.2.3_", "workflow-plugin-infra_0.0.0_")
			}
			write("plugin.json", stamp, 0o600)
			metadataCommit := commit
			if tc == "wrong-source" {
				metadataCommit = strings.Repeat("0", 40)
			}
			metadata := map[string]any{"project_name": id, "version": "1.2.3", "tag": tag, "commit": metadataCommit, "runtime": map[string]string{"goos": "linux", "goarch": "amd64"}}
			encoded, err := json.Marshal(metadata)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "oversized-metadata-json" {
				encoded = append(encoded, []byte(strings.Repeat(" ", 1048576))...)
			}
			write("dist/metadata.json", string(encoded), 0o600)
			var records []map[string]any
			for _, platform := range []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64", "windows/arm64"} {
				goos, arch, _ := strings.Cut(platform, "/")
				name := id
				if goos == "windows" {
					name += ".exe"
				}
				binary := "dist/" + goos + "-" + arch + "/" + name
				write(binary, platform+" inert binary\n", 0o700)
				record := map[string]any{"type": "Binary", "internal_type": 4, "goos": goos, "goarch": arch, "name": name, "path": binary, "extra": map[string]string{"ID": id}}
				alter := platform == "linux/amd64"
				if alter && tc == "wrong-build-id" {
					record["extra"] = map[string]string{"ID": "other"}
				}
				if alter && tc == "noncanonical-binary" {
					record["path"] = "dist/../" + binary
				}
				if !(alter && tc == "missing-platform") {
					records = append(records, record)
				}
				if alter && tc == "duplicate-platform" {
					records = append(records, record)
				}
				file, err := os.Create(filepath.Join(work, "dist", id+"_1.2.3_"+goos+"_"+arch+".tar.gz"))
				if err != nil {
					t.Fatal(err)
				}
				gz := gzip.NewWriter(file)
				tw := tar.NewWriter(gz)
				members := []string{"plugin.contracts.json", "plugin.json", name}
				if alter && tc == "missing-member" {
					members = members[1:]
				}
				if alter && tc == "duplicate-member" {
					members = append(members, "plugin.json")
				}
				for _, member := range members {
					path := member
					if member == name {
						path = binary
					}
					raw, err := os.ReadFile(filepath.Join(work, filepath.FromSlash(path)))
					if err != nil {
						t.Fatal(err)
					}
					if alter && tc == "high-ratio-member" && member == name {
						raw = append(raw, make([]byte, 256<<10)...)
					}
					if alter && ((tc == "wrong-member-bytes" && member == "plugin.contracts.json") || (tc == "wrong-binary-bytes" && member == name)) {
						raw = append(raw, []byte("foreign\n")...)
					}
					hdr := &tar.Header{Name: member, Mode: 0o600, Size: int64(len(raw)), Typeflag: tar.TypeReg}
					if alter && tc == "link-member" && member == "plugin.contracts.json" {
						hdr.Typeflag, hdr.Linkname, hdr.Size, raw = tar.TypeSymlink, "plugin.json", 0, nil
					}
					if err := tw.WriteHeader(hdr); err != nil {
						t.Fatal(err)
					}
					if _, err := tw.Write(raw); err != nil {
						t.Fatal(err)
					}
				}
				if alter && tc == "many-members" {
					for i := range 512 {
						extra := strings.Repeat("x", 32) + strings.Repeat("y", i%8)
						hdr := &tar.Header{Name: extra, Typeflag: tar.TypeReg, Mode: 0o600}
						if err := tw.WriteHeader(hdr); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := tw.Close(); err != nil {
					t.Fatal(err)
				}
				if err := gz.Close(); err != nil {
					t.Fatal(err)
				}
				if err := file.Close(); err != nil {
					t.Fatal(err)
				}
				if tc == "concatenated-extra-member" && alter {
					// A second complete gzip/tar stream after a valid first
					// end-of-archive marker must not hide an extra member.
					extra, err := os.OpenFile(filepath.Join(work, "dist", id+"_1.2.3_"+goos+"_"+arch+".tar.gz"), os.O_WRONLY|os.O_APPEND, 0)
					if err != nil {
						t.Fatal(err)
					}
					secondGzip := gzip.NewWriter(extra)
					secondTar := tar.NewWriter(secondGzip)
					if err := secondTar.WriteHeader(&tar.Header{Name: "foreign-member", Typeflag: tar.TypeReg, Mode: 0o600}); err != nil {
						t.Fatal(err)
					}
					if err := secondTar.Close(); err != nil {
						t.Fatal(err)
					}
					if err := secondGzip.Close(); err != nil {
						t.Fatal(err)
					}
					if err := extra.Close(); err != nil {
						t.Fatal(err)
					}
				}
				if tc == "malformed-gzip" && alter {
					write("dist/"+id+"_1.2.3_"+goos+"_"+arch+".tar.gz", "not a gzip archive\n", 0o600)
				}
				if tc == "oversized-archive" && platform == "darwin/amd64" {
					// A sparse logical size increase needs no 1 GiB payload.
					if err := os.Truncate(filepath.Join(work, "dist", id+"_1.2.3_"+goos+"_"+arch+".tar.gz"), 1073741825); err != nil {
						t.Fatal(err)
					}
				}
			}
			encoded, err = json.Marshal(records)
			if err != nil {
				t.Fatal(err)
			}
			if tc == "oversized-artifact-json" {
				encoded = append(encoded, []byte(strings.Repeat(" ", 1048576))...)
			}
			write("dist/artifacts.json", string(encoded), 0o600)
			cmd := exec.Command("bash", "-c", run)
			cmd.Dir = work
			cmd.Env = append(env, "GITHUB_REF_NAME="+tag, "GITHUB_SHA="+commit)
			out, err := cmd.CombinedOutput()
			if tc == "exact" {
				if err != nil || !strings.Contains(string(out), "Verified six exact flat archive payloads") {
					t.Fatalf("exact archive custody failed: %v %s", err, out)
				}
			} else if err == nil {
				t.Fatal("invalid archive custody accepted")
			} else {
				switch tc {
				case "oversized-archive":
					if !strings.Contains(string(out), "release archive size out of bounds") {
						t.Fatalf("oversized input was not refused by the pre-parse size guard: %s", out)
					}
				case "many-members", "verbose-overflow":
					if !strings.Contains(string(out), "release archive metadata") {
						t.Fatalf("bounded metadata refusal missing: %s", out)
					}
				case "high-ratio-member":
					if !strings.Contains(string(out), "release archive member size/read refused") {
						t.Fatalf("bounded member refusal missing: %s", out)
					}
				case "tar-timeout", "malformed-gzip":
					if !strings.Contains(string(out), "release archive metadata read refused") {
						t.Fatalf("archive read refusal missing: %s", out)
					}
				}
			}
			if tc == "tar-timeout" || tc == "verbose-overflow" {
				calls, err := os.ReadFile(filepath.Join(work, "timeout.receipt"))
				if err != nil || !strings.Contains(string(calls), "--signal=TERM --kill-after=5s 30s tar") {
					t.Fatalf("exact bounded tar invocation was not observed: %v %q", err, calls)
				}
			}
		})
	}
}
