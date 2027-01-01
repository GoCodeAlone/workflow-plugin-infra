package internal

import (
	"reflect"
	"strings"
	"testing"

	"github.com/GoCodeAlone/workflow-plugin-infra/internal/contracts"
	sdk "github.com/GoCodeAlone/workflow/plugin/external/sdk"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func TestInfraAdminTypedServiceContract(t *testing.T) {
	explicit := &contracts.InfraAdminContributionConfig{
		Enabled: true, Module: "admin", Id: "fixture", Title: "Fixture",
		Category: "platform", Path: "/admin/fixture", RenderMode: "iframe",
		AppContext: "fixture-app", Permissions: []string{"infra:resource:read"},
	}
	disabled := proto.Clone(explicit).(*contracts.InfraAdminContributionConfig)
	disabled.Enabled = false
	defaults := &contracts.InfraAdminContributionConfig{
		Enabled: true, Module: "admin", Id: "infra-resources", Title: "Infrastructure",
		Category: "operations", Path: "/admin/default", RenderMode: "iframe",
		AppContext: "app", Permissions: []string{"infra:resource:read", "infra:plan", "infra:apply", "infra:exec:direct"},
	}
	pack := func(t *testing.T, msg proto.Message) *anypb.Any {
		t.Helper()
		value, err := anypb.New(msg)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	for _, tc := range []struct {
		name   string
		config *contracts.InfraAdminContributionConfig
		want   *contracts.InfraAdminContributionConfig
	}{
		{"explicit", explicit, explicit},
		{"disabled", disabled, disabled},
		{"defaults", nil, defaults},
	} {
		t.Run(tc.name, func(t *testing.T) {
			provider := NewInfraPlugin().(sdk.TypedModuleProvider)
			module, err := provider.CreateTypedModule("infra.admin", "fixture", pack(t, &contracts.InfraAdminConfig{
				Prefix: "/admin/default", Admin: tc.config,
			}))
			if err != nil {
				t.Fatal(err)
			}
			invoker, ok := module.(sdk.TypedServiceInvoker)
			if !ok {
				t.Fatal("infra.admin declared strict service does not implement TypedServiceInvoker")
			}
			input := pack(t, &contracts.GetAdminContributionInput{})
			output, err := invoker.InvokeTypedMethod("AdminContribution", input)
			if err != nil || output == nil {
				t.Fatalf("typed call: %v", err)
			}
			var got contracts.GetAdminContributionOutput
			if err := output.UnmarshalTo(&got); err != nil {
				t.Fatal(err)
			}
			want := &contracts.GetAdminContributionOutput{Enabled: tc.want.Enabled, Contribution: tc.want}
			if !proto.Equal(&got, want) {
				t.Fatalf("typed contribution: got %v, want %v", &got, want)
			}
			legacy, err := module.(sdk.ServiceInvoker).InvokeMethod("AdminContribution", nil)
			if err != nil {
				t.Fatal(err)
			}
			c := tc.want
			wantLegacy := map[string]any{
				"enabled": c.Enabled,
				"contribution": map[string]any{
					"enabled": c.Enabled, "module": c.Module, "id": c.Id, "title": c.Title,
					"category": c.Category, "path": c.Path, "render_mode": c.RenderMode,
					"app_context": c.AppContext, "permissions": c.Permissions,
				},
			}
			if !reflect.DeepEqual(legacy, wantLegacy) {
				t.Fatalf("legacy contribution: got %v, want %v", legacy, wantLegacy)
			}
			for _, invalid := range []struct {
				name, method string
				input        *anypb.Any
				wantError    string
			}{
				{"missing", "AdminContribution", nil, "required"},
				{"wrong_type", "AdminContribution", pack(t, &contracts.InfraAdminConfig{}), "input"},
				{"malformed", "AdminContribution", &anypb.Any{TypeUrl: input.TypeUrl, Value: []byte{0x0a, 0xff}}, "input"},
				{"unknown_field", "AdminContribution", &anypb.Any{TypeUrl: input.TypeUrl, Value: []byte{0x08, 0x01}}, "unknown fields"},
				{"unknown_method", "Unrecognized", input, "not supported"},
			} {
				t.Run(invalid.name, func(t *testing.T) {
					out, err := invoker.InvokeTypedMethod(invalid.method, invalid.input)
					if out != nil || err == nil || !strings.Contains(err.Error(), invalid.wantError) {
						t.Fatalf("invalid call accepted or wrong refusal: output=%v error=%v", out, err)
					}
				})
			}
		})
	}
}
