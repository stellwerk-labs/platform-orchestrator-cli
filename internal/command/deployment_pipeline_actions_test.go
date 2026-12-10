package command

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	dp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-dp"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const pipelineActionsOrg = "pipeline-wire"

// These tests exercise Cobra and the generated clients over actual HTTP. The
// service suites own permission, persistence and Runner execution assertions.
func pipelineHTTPContext(t *testing.T, handler http.HandlerFunc) (context.Context, *httptest.Server) {
	t.Helper()
	t.Setenv("PO_ORG_ID", pipelineActionsOrg)
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	ctx := withConfiguration(t.Context(), config.Config{DefaultOrg: pipelineActionsOrg})
	ctx, err := withClients(ctx, server.URL, pipelineActionsOrg, "pipeline-fixture-token")
	require.NoError(t, err)
	return ctx, server
}

func pipelinePendingReceipt(deployment, control uuid.UUID, action string) dp.DeploymentPipelineControlReceipt {
	return dp.DeploymentPipelineControlReceipt{
		Id: control, DeploymentId: deployment, ActorId: uuid.New(), Action: dp.DeploymentPipelineControlReceiptAction(action), Status: "pending",
		CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
}

func writePipelineHTTP(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	assert.NoError(t, json.NewEncoder(w).Encode(value))
}

func TestDeploymentPipelineControlsHTTP(t *testing.T) {
	deployment, control := uuid.New(), uuid.New()
	subject := strings.Repeat("a", 64)
	for _, test := range []struct {
		action string
		flags  []string
		body   string
	}{
		{"approve", []string{"--subject", subject}, `{"action":"approve","subject":"` + subject + `"}`},
		{"deny", []string{"--subject", subject}, `{"action":"deny","subject":"` + subject + `"}`},
		{"cancel", nil, `{"action":"cancel"}`},
		{"repair", []string{"--failed-step", "bootstrap", "--revision", "7"}, `{"action":"repair","failed_step":"bootstrap","revision":7}`},
	} {
		t.Run(test.action, func(t *testing.T) {
			calls := 0
			ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
				calls++
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/orgs/"+pipelineActionsOrg+"/deployments/"+deployment.String()+"/pipeline/controls", r.URL.Path)
				assert.Equal(t, "Bearer pipeline-fixture-token", r.Header.Get("Authorization"))
				assert.Equal(t, "stable-"+test.action, r.Header.Get("Idempotency-Key"))
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				assert.JSONEq(t, test.body, string(raw))
				writePipelineHTTP(t, w, http.StatusAccepted, pipelinePendingReceipt(deployment, control, test.action))
			})
			args := append([]string{"deployments", test.action, deployment.String(), "--request-key", "stable-" + test.action}, test.flags...)
			output, messages, err := executeAndResetCommand(ctx, RootCmd, args)
			require.NoError(t, err)
			assert.Equal(t, 1, calls)
			require.Contains(t, messages, "awaiting site confirmation")
			require.NotContains(t, messages, "completed")
			var receipt dp.DeploymentPipelineControlReceipt
			require.NoError(t, json.Unmarshal([]byte(output), &receipt))
			assert.Equal(t, control, receipt.Id)
			require.EqualValues(t, "pending", receipt.Status)
		})
	}
}

func TestDeploymentPipelineInvalidAuthorityNeverSendsHTTP(t *testing.T) {
	ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid authority sent a request")
		w.WriteHeader(http.StatusBadRequest)
	})
	id := uuid.NewString()
	for _, args := range [][]string{
		{"deployments", "approve", id, "--subject", strings.Repeat("a", 64)},
		{"deployments", "approve", id, "--request-key", "key"},
		{"deployments", "deny", id, "--request-key", "key", "--subject", strings.Repeat("A", 64)},
		{"deployments", "repair", id, "--request-key", "key", "--failed-step", "bootstrap"},
		{"deployments", "repair", id, "--request-key", "key", "--failed-step", "", "--revision", "1"},
		{"deployments", "cancel", uuid.Nil.String(), "--request-key", "key"},
		{"deployments", "cancel", id, "--request-key", "bad\nkey"},
		{"deployments", "cancel", id, "--request-key", strings.Repeat("a", 129)},
		{"deployments", "apply-plan", id, "--request-key", "key"},
	} {
		t.Run(strings.Join(args[:2], " ")+fmt.Sprint(len(args))+strings.Join(args[3:], " "), func(t *testing.T) {
			output, _, err := executeAndResetCommand(ctx, RootCmd, args)
			require.Error(t, err)
			require.Empty(t, output)
		})
	}
}

func TestDeploymentPipelineControlRetryUsesSameIntent(t *testing.T) {
	deployment, control := uuid.New(), uuid.New()
	var requests []string
	ctx, server := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		requests = append(requests, r.Header.Get("Idempotency-Key")+" "+string(raw))
		if len(requests) == 1 {
			connection, _, err := w.(http.Hijacker).Hijack()
			if !assert.NoError(t, err) {
				return
			}
			assert.NoError(t, connection.Close())
			return
		}
		writePipelineHTTP(t, w, http.StatusAccepted, pipelinePendingReceipt(deployment, control, "cancel"))
	})
	// Avoid an automatic retry, so this test exercises an explicit command retry
	// after a lost response using the real generated client and HTTP transport.
	client, err := dp.NewClientWithResponses(server.URL, dp.WithHTTPClient(server.Client()))
	require.NoError(t, err)
	ctx = context.WithValue(ctx, DpClientContextKey, client)
	args := []string{"deployments", "cancel", deployment.String(), "--request-key", "keep-this-key"}
	output, _, err := executeAndResetCommand(ctx, RootCmd, args)
	require.ErrorContains(t, err, "unconfirmed")
	require.ErrorContains(t, err, `--request-key "keep-this-key"`)
	require.Empty(t, output)
	_, _, err = executeAndResetCommand(ctx, RootCmd, args)
	require.NoError(t, err)
	require.Len(t, requests, 2)
	assert.Equal(t, requests[0], requests[1])
}

func TestDeploymentPipelineControlReadAndRefusalHTTP(t *testing.T) {
	deployment, control := uuid.New(), uuid.New()
	for _, outcome := range []string{"applied", "refused"} {
		t.Run(outcome, func(t *testing.T) {
			receipt := pipelinePendingReceipt(deployment, control, "cancel")
			receipt.Status = "resolved"
			receipt.Result = &dp.DeploymentPipelineControlResult{Version: "stellwerk.pipeline.control-result/v1", ControlId: control, RolloutId: deployment, Outcome: dp.DeploymentPipelineControlResultOutcome(outcome), Code: "control_scope_refused", Revision: 7}
			ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodGet, r.Method)
				assert.Equal(t, "/orgs/"+pipelineActionsOrg+"/deployments/"+deployment.String()+"/pipeline/controls/"+control.String(), r.URL.Path)
				writePipelineHTTP(t, w, http.StatusOK, receipt)
			})
			output, messages, err := executeAndResetCommand(ctx, RootCmd, []string{"get", "deployment-control", deployment.String(), control.String()})
			if outcome == "refused" {
				require.ErrorContains(t, err, "control_scope_refused")
			} else {
				require.NoError(t, err)
			}
			require.Contains(t, output, `"status": "resolved"`)
			require.NotContains(t, messages, "awaiting")
		})
	}
}

func TestDeploymentPipelinePlanActionsHTTP(t *testing.T) {
	deployment, created := uuid.New(), uuid.New()
	subject := strings.Repeat("b", 64)
	for _, action := range []string{"apply-plan", "replan"} {
		t.Run(action, func(t *testing.T) {
			ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, "/orgs/"+pipelineActionsOrg+"/deployments/"+deployment.String()+"/pipeline/actions/"+action, r.URL.Path)
				assert.Equal(t, "stable-plan-key", r.Header.Get("Idempotency-Key"))
				raw, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				want := `{}`
				if action == "apply-plan" {
					want = `{"subject":"` + subject + `"}`
				}
				assert.JSONEq(t, want, string(raw))
				writePipelineHTTP(t, w, http.StatusCreated, dp.DeploymentPipelineActionResponse{Id: created})
			})
			args := []string{"deployments", action, deployment.String(), "--request-key", "stable-plan-key"}
			if action == "apply-plan" {
				args = append(args, "--subject", subject)
			}
			output, _, err := executeAndResetCommand(ctx, RootCmd, args)
			require.NoError(t, err)
			require.Contains(t, output, created.String())
		})
	}
}

func TestDeploymentPipelineHTTPConflictAndReceiptScope(t *testing.T) {
	deployment := uuid.New()
	for _, test := range []struct {
		name   string
		status int
		body   any
		want   string
	}{
		{"conflict", http.StatusConflict, dp.Error{Error: "pipeline_control_conflict", Message: "intent changed"}, "pipeline_control_conflict"},
		{"forbidden", http.StatusForbidden, dp.Error{Error: "forbidden", Message: "deployment_write required"}, "deployment_write required"},
		{"wrong deployment", http.StatusAccepted, pipelinePendingReceipt(uuid.New(), uuid.New(), "cancel"), "invalid control receipt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, _ *http.Request) { writePipelineHTTP(t, w, test.status, test.body) })
			output, messages, err := executeAndResetCommand(ctx, RootCmd, []string{"deployments", "cancel", deployment.String(), "--request-key", "stable"})
			require.ErrorContains(t, err, test.want)
			require.Empty(t, output)
			require.NotContains(t, messages, "accepted")
		})
	}
}

func TestPipelineChoicesUsesDataPlaneCatalogueHTTP(t *testing.T) {
	ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/orgs/"+pipelineActionsOrg+"/projects/project/envs/environment/deployment-pipelines", r.URL.Path)
		writePipelineHTTP(t, w, http.StatusOK, map[string]any{"default_pipeline_id": "default", "items": []any{
			map[string]any{"id": "default", "version": 2, "name": "Apply", "strategy": "apply", "steps": []any{}, "compatible": true, "reason": ""},
			map[string]any{"id": "reviewed", "version": 1, "name": "Review", "strategy": "reviewed", "steps": []any{}, "compatible": false, "reason": "selected native task is not installed"},
		}})
	})
	output, _, err := executeAndResetCommand(ctx, RootCmd, []string{"get", "pipeline-choices", "project", "environment"})
	require.NoError(t, err)
	require.Contains(t, output, `"version": 2`)
	require.Contains(t, output, `"compatible": false`)
	require.Contains(t, output, "selected native task is not installed")
}
