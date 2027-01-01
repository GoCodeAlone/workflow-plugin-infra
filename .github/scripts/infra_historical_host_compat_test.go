//go:build linux

// Temporary, inert cross-version qualification on immutable Workflow v0.80.17.
// This is not product source, a release or proof of a real provider mutation.
package workflow

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/GoCodeAlone/modular"
	"github.com/GoCodeAlone/workflow/config"
	"github.com/GoCodeAlone/workflow/iac/iactest"
	"github.com/GoCodeAlone/workflow/interfaces"
	"github.com/GoCodeAlone/workflow/module"
	"github.com/GoCodeAlone/workflow/plugin"
	"github.com/GoCodeAlone/workflow/plugin/external"
	pb "github.com/GoCodeAlone/workflow/plugin/external/proto"
	pluginhttp "github.com/GoCodeAlone/workflow/plugins/http"
	plugininfra "github.com/GoCodeAlone/workflow/plugins/infra"
	pluginpipeline "github.com/GoCodeAlone/workflow/plugins/pipelinesteps"
	pluginplatform "github.com/GoCodeAlone/workflow/plugins/platform"
)

const infraCompatName = "workflow-plugin-infra"
const infraCompatVersion = "0.0.1"

// The coordinator supplies externally observed exact artifact hashes. There is
// no fallback, executable search, download or plugin registration.
func infraCompatCopy(t *testing.T, pathVar, hashVar, dest string, limit int64, mode os.FileMode) {
	t.Helper()
	path, digest := os.Getenv(pathVar), os.Getenv(hashVar)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(digest) {
		t.Fatalf("missing or invalid %s/%s custody", pathVar, hashVar)
	}
	canonical, err := filepath.EvalSymlinks(path)
	if err != nil || canonical != path {
		t.Fatalf("%s is not an exact physical path", pathVar)
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > limit {
		t.Fatalf("%s is not a bounded regular input", pathVar)
	}
	in, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	held, err := in.Stat()
	if err != nil || !os.SameFile(info, held) || held.Size() != info.Size() {
		t.Fatal("input identity changed")
	}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(in, limit+1))
	closeErr := out.Close()
	if copyErr != nil || closeErr != nil || n != info.Size() || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		t.Fatal("exact input bytes not proved")
	}
	after, err := in.Stat()
	if err != nil || !os.SameFile(held, after) || after.Size() != n {
		t.Fatal("held input identity changed")
	}
}

type infraCompatDriver struct {
	iactest.NoopDriver
	mutations int
}

func (d *infraCompatDriver) Create(context.Context, interfaces.ResourceSpec) (*interfaces.ResourceOutput, error) {
	d.mutations++
	return nil, fmt.Errorf("fixture refuses create")
}
func (d *infraCompatDriver) Update(context.Context, interfaces.ResourceRef, interfaces.ResourceSpec) (*interfaces.ResourceOutput, error) {
	d.mutations++
	return nil, fmt.Errorf("fixture refuses update")
}
func (d *infraCompatDriver) Delete(context.Context, interfaces.ResourceRef) error {
	d.mutations++
	return fmt.Errorf("fixture refuses delete")
}

type infraCompatProvider struct {
	iactest.NoopProvider
	driver                                         infraCompatDriver
	driverCalls, statusCalls, planCalls, mutations int
}

func (p *infraCompatProvider) ResourceDriver(typ string) (interfaces.ResourceDriver, error) {
	p.driverCalls++
	if typ != "infra.dns" {
		return nil, fmt.Errorf("unexpected fixture driver %q", typ)
	}
	return &p.driver, nil
}
func (p *infraCompatProvider) Status(_ context.Context, refs []interfaces.ResourceRef) ([]interfaces.ResourceStatus, error) {
	p.statusCalls++
	if len(refs) != 0 {
		return nil, fmt.Errorf("unexpected fixture status scope")
	}
	return nil, nil
}
func (p *infraCompatProvider) Plan(_ context.Context, desired []interfaces.ResourceSpec, current []interfaces.ResourceState) (*interfaces.IaCPlan, error) {
	p.planCalls++
	if len(current) != 0 || len(desired) != 1 || desired[0].Name != "fixture-dns" || desired[0].Type != "infra.dns" || desired[0].Config["domain"] != "example.invalid" {
		return nil, fmt.Errorf("unexpected fixture plan input")
	}
	return &interfaces.IaCPlan{ID: "fixture-plan", Actions: []interfaces.PlanAction{{Action: "create", Resource: desired[0]}}}, nil
}
func (p *infraCompatProvider) Apply(context.Context, *interfaces.IaCPlan) (*interfaces.ApplyResult, error) {
	p.mutations++
	return nil, fmt.Errorf("fixture refuses apply")
}
func (p *infraCompatProvider) Destroy(context.Context, []interfaces.ResourceRef) (*interfaces.DestroyResult, error) {
	p.mutations++
	return nil, fmt.Errorf("fixture refuses destroy")
}

func TestInfraCrossVersionHostConfigured(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	dir := filepath.Join(root, "plugins", infraCompatName)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	plugins := filepath.Dir(dir)
	bin := filepath.Join(dir, infraCompatName)
	manifest := filepath.Join(dir, "plugin.json")
	infraCompatCopy(t, "INFRA_COMPAT_BINARY", "INFRA_COMPAT_BINARY_SHA256", bin, 1<<30, 0o700)
	infraCompatCopy(t, "INFRA_COMPAT_MANIFEST", "INFRA_COMPAT_MANIFEST_SHA256", manifest, 1<<20, 0o600)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var declared struct {
		Name             string `json:"name"`
		Version          string `json:"version"`
		MinEngineVersion string `json:"minEngineVersion"`
	}
	if err := json.Unmarshal(raw, &declared); err != nil || declared.Name != infraCompatName || declared.Version != infraCompatVersion || declared.MinEngineVersion != "0.80.17" {
		t.Fatal("wrong exact staged manifest identity or floor")
	}
	lock := func(digest string) {
		t.Helper()
		body := fmt.Sprintf("plugins:\n  %s:\n    sha256: %s\n", infraCompatName, digest)
		if err := os.WriteFile(filepath.Join(root, ".wfctl.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manager := external.NewExternalPluginManager(plugins, log.New(io.Discard, "", 0))
	defer manager.Shutdown()
	names, err := manager.DiscoverPlugins()
	if err != nil || !reflect.DeepEqual(names, []string{infraCompatName}) {
		t.Fatalf("exact discovery: %v %v", names, err)
	}
	t.Run("wrong-pinned-hash", func(t *testing.T) {
		lock(strings.Repeat("0", 64))
		if _, err := manager.LoadPlugin(infraCompatName); err == nil || !strings.Contains(err.Error(), "integrity check failed") || manager.IsLoaded(infraCompatName) {
			t.Fatal("incorrect lock hash was not rejected before load")
		}
	})
	lock(os.Getenv("INFRA_COMPAT_BINARY_SHA256"))
	a, err := manager.LoadPlugin(infraCompatName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := manager.UnloadPlugin(infraCompatName); err != nil || manager.IsLoaded(infraCompatName) {
			t.Errorf("manager unload did not settle: %v", err)
		}
	}()
	if !manager.IsLoaded(infraCompatName) || a.Name() != infraCompatName || a.Version() != infraCompatVersion {
		t.Fatal("real plugin not loaded with exact runtime identity")
	}
	reg := a.ContractRegistry()
	if a.ContractRegistryError() != nil || reg == nil || len(reg.Contracts) != 3 || reg.FileDescriptorSet == nil {
		t.Fatal("strict registry not obtained from actual plugin")
	}
	for _, c := range reg.Contracts {
		if c.Mode != pb.ContractMode_CONTRACT_MODE_STRICT_PROTO {
			t.Fatal("non-strict registry entry")
		}
	}
	mods := a.ModuleFactories()
	if len(mods) != 2 || mods["infra.admin"] == nil || mods["infra.http_redirect"] == nil || len(a.StepFactories()) != 0 || len(a.TriggerFactories()) != 0 {
		t.Fatal("actual plugin capability inventory changed")
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	app := modular.NewStdApplication(nil, logger)
	provider := &infraCompatProvider{}
	if err := app.RegisterService("fixture-provider", provider); err != nil {
		t.Fatal(err)
	}
	engine := NewStdEngine(app, logger)
	for _, p := range []plugin.EnginePlugin{pluginhttp.New(), plugininfra.New(), pluginpipeline.New(), pluginplatform.New(), a} {
		if err := engine.LoadPlugin(p); err != nil {
			t.Fatalf("real host plugin load: %v", err)
		}
	}
	cfgPath := filepath.Join(root, "fixture.yaml")
	const yaml = `modules:
  - name: router
    type: http.router
    config: {}
  - name: fixture-admin
    type: infra.admin
    config:
      prefix: /admin/fixture
      admin:
        enabled: true
        id: fixture-admin
        title: Fixture Infra
        category: operations
        path: /admin/fixture
        render_mode: iframe
        app_context: app
        permissions: [infra:resource:read]
  - name: fixture-redirect
    type: infra.http_redirect
    config:
      provider: fixture-provider
      domain: example.invalid
      from_host: example.invalid
      target_url: https://target.invalid/
      status_code: 302
      enabled: true
  - name: fixture-dns
    type: infra.dns
    config:
      provider: fixture-provider
      size: s
      domain: example.invalid
pipelines:
  fixture-plan:
    steps:
      - name: plan
        type: step.iac_provider_plan
        config:
          provider: fixture-provider
          specs:
            - name: fixture-dns
              type: infra.dns
              config:
                domain: example.invalid
`
	if err := os.WriteFile(cfgPath, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFromFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	if err := engine.BuildFromConfig(cfg); err != nil {
		t.Fatalf("real configured engine build: %v", err)
	}
	defer func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		if err := engine.Stop(stopCtx); err != nil {
			t.Errorf("stop engine: %v", err)
		}
		for _, name := range []string{"fixture-admin", "fixture-redirect", "infra-admin"} {
			if remote, ok := app.GetModule(name).(*external.RemoteModule); ok {
				if err := remote.Destroy(); err != nil {
					t.Errorf("destroy %s handle: %v", name, err)
				}
			}
		}
	}()
	admin, ok := app.GetModule("fixture-admin").(*external.RemoteModule)
	if !ok {
		t.Fatal("real old configured admin remote missing")
	}
	if _, ok := app.GetModule("fixture-redirect").(*external.RemoteModule); !ok {
		t.Fatal("real old configured redirect remote missing")
	}
	// The real plugin config fragment adds its own admin and static modules.
	// Satisfy its declared router dependency without a server or listener.
	if _, ok := app.GetModule("infra-admin").(*external.RemoteModule); !ok {
		t.Fatal("plugin fragment admin remote missing")
	}
	router, ok := app.GetModule("router").(*module.StandardHTTPRouter)
	if !ok {
		t.Fatal("host-owned router missing")
	}
	static, ok := app.GetModule("infra-admin-static").(*module.StaticFileServer)
	if !ok || static.Prefix() != "/admin/infra" || !static.SPAFallbackEnabled() {
		t.Fatal("plugin fragment static file module missing or misconfigured")
	}
	if _, ok := app.GetModule("fixture-dns").(*module.InfraModule); !ok {
		t.Fatal("generic resource did not remain host-owned")
	}
	if err := engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if !router.HasRoute("GET", "/admin/infra/{path...}") {
		t.Fatal("real host did not wire plugin fragment static route")
	}
	t.Run("real-host-owned-plan", func(t *testing.T) {
		result, err := engine.ExecutePipeline(ctx, "fixture-plan", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		plan, ok := result["plan"].(map[string]any)
		hash, _ := result["desired_hash"].(string)
		if !ok || plan["id"] != "fixture-plan" || plan["plan_hash"] != hash ||
			!regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(hash) || result["provider"] != "fixture-provider" ||
			provider.driverCalls != 1 || provider.statusCalls != 1 || provider.planCalls != 1 ||
			provider.mutations != 0 || provider.driver.mutations != 0 {
			t.Fatalf("inert host-owned plan did not prove exact routing and no mutation: %v", result)
		}
	})
	t.Run("real-configured-strict-admin-service", func(t *testing.T) {
		result, err := admin.InvokeServiceContext(ctx, "AdminContribution", map[string]any{})
		if err != nil {
			t.Fatalf("real old host strict admin invocation: %v", err)
		}
		want := map[string]any{
			"enabled": true,
			"contribution": map[string]any{
				"enabled": true, "module": "admin", "id": "fixture-admin",
				"title": "Fixture Infra", "category": "operations", "path": "/admin/fixture",
				"render_mode": "iframe", "app_context": "app", "permissions": []any{"infra:resource:read"},
			},
		}
		if !reflect.DeepEqual(result, want) {
			t.Fatalf("strict admin response: got %v want %v", result, want)
		}
		if _, err := admin.InvokeServiceContext(ctx, "AdminContribution", map[string]any{"unknown_field": true}); err == nil {
			t.Fatal("old host accepted an unknown strict input field")
		}
	})
	if provider.mutations != 0 || provider.driver.mutations != 0 {
		t.Fatal("fixture attempted provider mutation")
	}
}
