package command

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/fatih/color"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
	dp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-dp"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/config"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/ref"
)

const (
	handOverTestOrg        = "hand-over-org"
	handOverTestPath       = "/orgs/" + handOverTestOrg + "/projects/" + testProjectId + "/envs/" + testEnvId + "/hand-over-runner"
	handOverTestFrom       = "job-runner"
	handOverTestRunner     = "my-agent"
	handOverTestReason     = "move to the agent"
	handOverTestAnchor     = "44444444-4444-4444-8444-444444444444"
	handOverTestDeployment = "55555555-5555-4555-8555-555555555555"
)

// handOverServer is a Data Plane fake for the hand-over route that speaks the
// vendored contract to the real generated client. It answers every hand-over
// with status and body, or drops the connection when status is 0, and records
// the request bodies it received.
type handOverServer struct {
	t      *testing.T
	mu     sync.Mutex
	status int
	body   any
	bodies []map[string]any
}

func newHandOverServer(t *testing.T, status int, body any) (*handOverServer, context.Context) {
	t.Helper()
	fixture := &handOverServer{t: t, status: status, body: body}
	server := httptest.NewServer(http.HandlerFunc(fixture.serveHTTP))
	t.Cleanup(server.Close)
	cpc, err := cp.NewClientWithResponses(server.URL)
	require.NoError(t, err)
	dpc, err := dp.NewClientWithResponses(server.URL)
	require.NoError(t, err)
	ctx := context.WithValue(context.Background(), ConfigContextKey, config.Config{DefaultOrg: handOverTestOrg})
	ctx = context.WithValue(ctx, CpClientContextKey, cpc)
	ctx = context.WithValue(ctx, DpClientContextKey, dpc)
	t.Setenv("PO_API_URL", server.URL)
	cobra.EnableTraverseRunHooks = true
	color.NoColor = true
	return fixture, ctx
}

func (f *handOverServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Method != http.MethodPost || r.URL.Path != handOverTestPath {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var body map[string]any
	assert.NoError(f.t, json.NewDecoder(r.Body).Decode(&body))
	f.bodies = append(f.bodies, body)
	if f.status == 0 {
		conn, _, err := w.(http.Hijacker).Hijack()
		if assert.NoError(f.t, err) {
			assert.NoError(f.t, conn.Close())
		}
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(f.status)
	if raw, ok := f.body.(string); ok {
		_, _ = w.Write([]byte(raw))
		return
	}
	assert.NoError(f.t, json.NewEncoder(w).Encode(f.body))
}

func (f *handOverServer) requests() []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bodies
}

func handOverArgs(extra ...string) []string {
	return append([]string{orgFlag, handOverTestOrg, "environments", "hand-over-runner", testProjectId, testEnvId, "--runner", handOverTestRunner, reasonArg, handOverTestReason}, extra...)
}

func handOverTestRecord() dp.EnvironmentHandoff {
	return dp.EnvironmentHandoff{
		HandoffId: uuid.New(), EnvironmentUuid: uuid.New(), FromRunnerId: handOverTestFrom, RunnerId: handOverTestRunner,
		AnchorDeploymentId: ref.Ref(uuid.MustParse(handOverTestAnchor)), AttestedDeploymentIds: []uuid.UUID{}, ActorId: uuid.New(),
		Reason: handOverTestReason,
	}
}

// handOverStdin answers the confirmation prompt with input.
func handOverStdin(t *testing.T, input string) {
	t.Helper()
	RootCmd.SetIn(strings.NewReader(input))
	t.Cleanup(func() { RootCmd.SetIn(nil) })
}

func TestHandOverRunnerSendsTheConfirmedRequest(t *testing.T) {
	fixture, ctx := newHandOverServer(t, http.StatusCreated, handOverTestRecord())
	handOverStdin(t, testProjectId+"/"+testEnvId+"\n")

	_, stderr, err := executeAndResetCommand(ctx, RootCmd, handOverArgs())
	require.NoError(t, err)
	require.Contains(t, stderr, "This hand-over cannot be undone")
	require.Equal(t, []map[string]any{{
		"runner_id": handOverTestRunner, "reason": handOverTestReason, "attest_legacy_writers_stopped": false, "dry_run": false,
	}}, fixture.requests())
}

func TestHandOverRunnerReportsWhatTheAnswerMeans(t *testing.T) {
	replayed := handOverTestRecord()
	replayed.Replayed = true
	dryRun := handOverTestRecord()
	dryRun.DryRun, dryRun.AnchorDeploymentId = true, nil
	for name, tc := range map[string]struct {
		status int
		record dp.EnvironmentHandoff
		args   []string
		want   string
	}{
		"committed": {status: http.StatusCreated, record: handOverTestRecord(), args: []string{noPromptFlag},
			want: "Environment 'my-env' in project 'my-project' handed over from Runner 'job-runner' to Runner 'my-agent', continuing from state deployment " + handOverTestAnchor + ". It deploys only through 'my-agent' from now on."},
		"replayed": {status: http.StatusOK, record: replayed, args: []string{noPromptFlag},
			want: "Environment 'my-env' in project 'my-project' was already handed over to Runner 'my-agent'; nothing changed."},
		"dry run": {status: http.StatusOK, record: dryRun, args: []string{dryRunFlag},
			want: "Dry run passed: environment 'my-env' in project 'my-project' can be handed over from Runner 'job-runner' to Runner 'my-agent', with no state deployment to continue from. Nothing was recorded."},
	} {
		t.Run(name, func(t *testing.T) {
			_, ctx := newHandOverServer(t, tc.status, tc.record)
			stdout, stderr, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(append(tc.args, outFlag, jsonOutput)...))
			require.NoError(t, err)
			require.Contains(t, stderr, tc.want+"\n")
			var printed dp.EnvironmentHandoff
			require.NoError(t, json.Unmarshal([]byte(stdout), &printed))
			require.Equal(t, tc.record.HandoffId, printed.HandoffId)
		})
	}
}

func TestHandOverRunnerDryRunNeverPrompts(t *testing.T) {
	fixture, ctx := newHandOverServer(t, http.StatusConflict, `{"error":"rules_do_not_select_target","message":"the Runner rules select another Runner","details":{"blockers":[{"code":"rules_do_not_select_target","message":"the Runner rules select another Runner"}]}}`)
	handOverStdin(t, "")

	_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(dryRunFlag))
	require.EqualError(t, err, "hand-over of environment 'my-env' refused, nothing was recorded:\n  - rules_do_not_select_target: the Runner rules select another Runner")
	require.Len(t, fixture.requests(), 1)
	require.Equal(t, true, fixture.requests()[0]["dry_run"])
}

func TestHandOverRunnerRefusedConfirmationSendsNothing(t *testing.T) {
	fixture, ctx := newHandOverServer(t, http.StatusCreated, handOverTestRecord())
	handOverStdin(t, testEnvId+"\n")

	_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs())
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, fixture.requests())
}

func TestHandOverRunnerListsEveryBlocker(t *testing.T) {
	refusal := dp.EnvironmentHandoffRefusal{Error: "environment_busy", Message: "deployment '" + handOverTestAnchor + "' is still executing"}
	refusal.Details.Blockers = []dp.EnvironmentHandoffBlocker{
		{Code: "environment_busy", Message: refusal.Message},
		{Code: "outcome_unreconciled", Message: "a prior state-writing Deployment has no Runner stop proof", DeploymentId: ref.Ref(uuid.MustParse(handOverTestDeployment))},
		{Code: "state_configuration_differs", Message: "the Runners have different state configurations"},
	}
	_, ctx := newHandOverServer(t, http.StatusConflict, refusal)

	_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(noPromptFlag))
	require.EqualError(t, err, "hand-over of environment 'my-env' refused, nothing was recorded:\n"+
		"  - environment_busy: deployment '"+handOverTestAnchor+"' is still executing\n"+
		"  - outcome_unreconciled: a prior state-writing Deployment has no Runner stop proof (deployment "+handOverTestDeployment+")\n"+
		"  - state_configuration_differs: the Runners have different state configurations")
}

func TestHandOverRunnerExplainsAnUnknownOutcome(t *testing.T) {
	unavailable := `{"error":"deployment_admission_unavailable","message":"Core did not confirm the hand-over"}`
	fenced := "It may be prepared, and then environment 'my-env' is fenced: new deployments are refused or wait in its queue. Repeat the same command: it finishes the hand-over, or clears it if Core refuses"
	for name, tc := range map[string]struct {
		status int
		args   []string
		want   []string
	}{
		"unavailable": {status: http.StatusServiceUnavailable, args: []string{noPromptFlag},
			want: []string{"the outcome of the hand-over is unknown (deployment_admission_unavailable: Core did not confirm the hand-over). " + fenced}},
		"server error": {status: http.StatusInternalServerError, args: []string{noPromptFlag},
			want: []string{"the outcome of the hand-over is unknown (status 500: " + unavailable + "). " + fenced}},
		"connection dropped": {args: []string{noPromptFlag},
			want: []string{"the outcome of the hand-over is unknown (", "EOF). " + fenced}},
		"dry run": {status: http.StatusServiceUnavailable, args: []string{dryRunFlag},
			want: []string{"the dry run could not finish (deployment_admission_unavailable: Core did not confirm the hand-over). A dry run records nothing; run it again later"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ctx := newHandOverServer(t, tc.status, unavailable)
			_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(tc.args...))
			for _, want := range tc.want {
				require.ErrorContains(t, err, want)
			}
		})
	}
}

func TestHandOverRunnerAttestationSetsTheField(t *testing.T) {
	fixture, ctx := newHandOverServer(t, http.StatusCreated, handOverTestRecord())

	_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(noPromptFlag, "--"+handOverAttestFlag))
	require.NoError(t, err)
	require.Len(t, fixture.requests(), 1)
	require.Equal(t, true, fixture.requests()[0]["attest_legacy_writers_stopped"])
}
