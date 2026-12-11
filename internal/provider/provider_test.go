package provider

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/joho/godotenv"
	"github.com/solarwinds/swo-sdk-go/swov1/models/operations"
)

type timeoutTestTransport func(*http.Request) (*http.Response, error)

func (f timeoutTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestConfigureRequestTimeout(t *testing.T) {
	for _, test := range []struct {
		name    string
		timeout types.Int64
		rest    time.Duration
		graphQL time.Duration
	}{
		{"null", types.Int64Null(), 30 * time.Second, 30 * time.Second},
		{"positive", types.Int64Value(10), 10 * time.Second, 10 * time.Second},
		{"zero", types.Int64Value(0), 0, 30 * time.Second},
		{"negative", types.Int64Value(-1), 0, 30 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			transport := timeoutTestTransport(func(req *http.Request) (*http.Response, error) {
				want := test.rest
				body := `{"name":"composite.test","formula":"sum(synthetics.https.response.time)"}`
				if req.Method == http.MethodPost {
					want = test.graphQL
					body = `{"data":{"user":{"currentOrganization":{"tokens":[{"id":"test"}]}}}}`
				}
				deadline, ok := req.Context().Deadline()
				if want == 0 {
					if ok {
						t.Errorf("%s: unexpected deadline %s", req.Method, deadline)
					}
				} else if remaining := time.Until(deadline); !ok || remaining <= want-time.Second || remaining > want {
					t.Errorf("%s: deadline present=%t, remaining=%s, want %s", req.Method, ok, remaining, want)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/json"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			})
			// REST uses the standard default transport. Keep this test serial.
			originalTransport := http.DefaultTransport
			http.DefaultTransport = transport
			t.Cleanup(func() { http.DefaultTransport = originalTransport })

			ctx := t.Context()
			p := New("test", transport)()
			var schemaResp provider.SchemaResponse
			p.Schema(ctx, provider.SchemaRequest{}, &schemaResp)
			state := tfsdk.State{Schema: schemaResp.Schema}
			if diags := state.Set(ctx, swoProviderModel{
				ApiToken:       types.StringValue("test"),
				BaseURL:        types.StringValue("http://localhost/v1/tfproxy"),
				RequestTimeout: test.timeout,
			}); diags.HasError() {
				t.Fatal(diags)
			}
			var resp provider.ConfigureResponse
			p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config(state)}, &resp)
			if resp.Diagnostics.HasError() {
				t.Fatal(resp.Diagnostics)
			}
			clients := resp.ResourceData.(providerClients)
			if _, err := clients.SwoV1Client.Metrics.GetMetricByName(ctx, operations.GetMetricByNameRequest{Name: "composite.test"}); err != nil {
				t.Fatal(err)
			}
			if _, err := clients.SwoClient.ApiTokenService().Read(ctx, "test"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func providerConfig() string {
	// Source the .env file in the root dir if it exists.
	// Set SWO_API_TOKEN, SWO_BASE_URL in the .env
	envPath := filepath.Join("..", "..", ".env")
	if err := godotenv.Load(envPath); err != nil {
		log.Printf("Warning: Couldn't load .env file: %v", err)
	}

	return fmt.Sprintln(`provider "swo" {
		request_timeout = 10
	}`)
}

// testAccProtoV6ProviderFactories are used to instantiate a provider during
// acceptance testing. The factory function will be invoked for every Terraform
// CLI command executed to create a provider server to which the CLI can
// reattach.
var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"swo": providerserver.NewProtocol6WithError(New("test", nil)()),
}

func testAccPreCheck(_ *testing.T) {
	// You can add code here to run prior to any test case execution, for example assertions
	// about the appropriate environment variables being set are common to see in a pre-check
	// function.
}
