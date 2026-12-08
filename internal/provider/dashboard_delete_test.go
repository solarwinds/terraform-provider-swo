package provider

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/cenkalti/backoff/v5"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
)

type dashboardDeleteTransport func(*http.Request) (*http.Response, error)

func (f dashboardDeleteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDashboardDeleteState(t *testing.T) {
	for _, tt := range []struct {
		name   string
		status int
		body   string
		err    string
	}{
		{name: "rejected", status: 200, body: `{"data":{"deleteDashboard":{"success":false,"code":"FORBIDDEN","message":"denied"}}}`, err: "FORBIDDEN"},
		{name: "HTTP error", status: 401, body: `{"errors":[{"message":"unauthorized"}]}`, err: "401"},
		{name: "transport error", err: io.ErrUnexpectedEOF.Error()},
		{name: "already absent", status: 200, body: `{"data":{"deleteDashboard":{"success":false,"code":"NOT_FOUND","message":"absent"}}}`, err: "NOT_FOUND"},
		{name: "success", status: 200, body: `{"data":{"deleteDashboard":{"success":true}}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			requested := false
			transport := dashboardDeleteTransport(func(req *http.Request) (*http.Response, error) {
				requested = true
				body, err := io.ReadAll(req.Body)
				if err != nil {
					return nil, err
				}
				if !strings.Contains(string(body), `"id":"mock-dashboard"`) {
					t.Errorf("delete request did not target prior ID: %s", body)
				}
				if tt.status == 0 {
					return nil, backoff.Permanent(io.ErrUnexpectedEOF)
				}
				return &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader(tt.body))}, nil
			})
			server := providerserver.NewProtocol6(New("test", transport)())()
			schema, err := server.GetProviderSchema(ctx, &tfprotov6.GetProviderSchemaRequest{})
			if err != nil || len(schema.Diagnostics) != 0 {
				t.Fatalf("get provider schema: %+v, %v", schema, err)
			}
			config, err := server.ConfigureProvider(ctx, &tfprotov6.ConfigureProviderRequest{
				Config: &tfprotov6.DynamicValue{JSON: []byte(`{"api_token":"mock-only","base_url":"http://mock.invalid/graphql","request_timeout":5}`)},
			})
			if err != nil || len(config.Diagnostics) != 0 {
				t.Fatalf("configure provider: %+v, %v", config, err)
			}

			prior := &tfprotov6.DynamicValue{JSON: []byte(`{"id":"mock-dashboard","name":"delete test"}`)}
			resp, err := server.ApplyResourceChange(ctx, &tfprotov6.ApplyResourceChangeRequest{
				TypeName:     "swo_dashboard",
				PriorState:   prior,
				PlannedState: &tfprotov6.DynamicValue{JSON: []byte("null")},
			})
			if err != nil {
				t.Fatal(err)
			}
			if !requested {
				t.Fatal("expected the dashboard delete request")
			}
			valueType := schema.ResourceSchemas["swo_dashboard"].ValueType()
			got, err := resp.NewState.Unmarshal(valueType)
			if err != nil {
				t.Fatal(err)
			}
			if tt.err == "" {
				if len(resp.Diagnostics) != 0 || !got.IsNull() {
					t.Fatalf("successful deletion returned state %v and diagnostics %+v", got, resp.Diagnostics)
				}
				return
			}

			if len(resp.Diagnostics) != 1 || resp.Diagnostics[0].Severity != tfprotov6.DiagnosticSeverityError ||
				!strings.Contains(resp.Diagnostics[0].Detail, tt.err) {
				t.Fatalf("expected delete error containing %q, got %+v", tt.err, resp.Diagnostics)
			}
			want, err := prior.Unmarshal(valueType)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(want) {
				t.Errorf("failed deletion changed prior state (returned null: %t)", got.IsNull())
			}
		})
	}
}
