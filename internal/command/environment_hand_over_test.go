package command

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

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
// vendored contract to the real generated client. It answers every read or
// hand-over with status and body, or drops the connection when status is 0,
// and records the hand-over request bodies it received.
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
	if (r.Method != http.MethodPost && r.Method != http.MethodGet) || r.URL.Path != handOverTestPath {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if r.Method == http.MethodPost {
		var body map[string]any
		assert.NoError(f.t, json.NewDecoder(r.Body).Decode(&body))
		f.bodies = append(f.bodies, body)
	}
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

// handOverTestRecord is a committed hand-over.
func handOverTestRecord() dp.EnvironmentHandoff {
	return dp.EnvironmentHandoff{
		HandoffId: uuid.New(), EnvironmentUuid: uuid.New(), FromRunnerId: handOverTestFrom, RunnerId: handOverTestRunner,
		AnchorDeploymentId: ref.Ref(uuid.MustParse(handOverTestAnchor)), AttestedDeploymentIds: []uuid.UUID{}, ActorId: uuid.New(),
		Reason: handOverTestReason, State: ref.Ref(dp.EnvironmentHandoffStateCommitted),
		CreatedAt: ref.Ref(time.Date(2026, 12, 2, 8, 0, 0, 0, time.UTC)), CoreEpoch: ref.Ref(int64(7)),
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
	dryRun.DryRun, dryRun.AnchorDeploymentId, dryRun.State, dryRun.CreatedAt, dryRun.CoreEpoch = true, nil, nil, nil, nil
	prepared := handOverTestRecord()
	prepared.DryRun, prepared.State, prepared.CoreEpoch = true, ref.Ref(dp.EnvironmentHandoffStatePrepared), nil
	for name, tc := range map[string]struct {
		status int
		record dp.EnvironmentHandoff
		args   []string
		want   string
	}{
		"committed": {status: http.StatusCreated, record: handOverTestRecord(), args: []string{noPromptFlag},
			want: "Environment 'my-env' in project 'my-project' handed over from Runner 'job-runner' to Runner 'my-agent' (state committed), continuing from state deployment " + handOverTestAnchor + ". It deploys only through 'my-agent' from now on."},
		"replayed": {status: http.StatusOK, record: replayed, args: []string{noPromptFlag},
			want: "Environment 'my-env' in project 'my-project' was already handed over to Runner 'my-agent' (state committed); nothing changed."},
		"dry run": {status: http.StatusOK, record: dryRun, args: []string{dryRunFlag},
			want: "Dry run passed: environment 'my-env' in project 'my-project' can be handed over from Runner 'job-runner' to Runner 'my-agent', with no state deployment to continue from. Nothing was recorded."},
		"dry run over a prepared hand-over": {status: http.StatusOK, record: prepared, args: []string{dryRunFlag},
			want: "Dry run: a hand-over of environment 'my-env' in project 'my-project' to Runner 'my-agent' is already prepared (state prepared), and the environment is fenced: new deployments are refused or wait in its queue. Core would commit it now. Run the command without --dry-run to finish it, or to clear it if Core refuses."},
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

func TestHandOverRunnerSaysTheRecordedReasonApplies(t *testing.T) {
	note := "The hand-over keeps its recorded reason 'move to the agent'; this command's --reason was not recorded."
	for name, tc := range map[string]struct {
		reason string
		noted  bool
	}{
		"another reason":             {reason: "second attempt", noted: true},
		"same reason after trimming": {reason: "  " + handOverTestReason + " "},
	} {
		t.Run(name, func(t *testing.T) {
			replayed := handOverTestRecord()
			replayed.Replayed = true
			_, ctx := newHandOverServer(t, http.StatusOK, replayed)
			args := []string{orgFlag, handOverTestOrg, "environments", "hand-over-runner", testProjectId, testEnvId, "--runner", handOverTestRunner, reasonArg, tc.reason, noPromptFlag}
			_, stderr, err := executeAndResetCommand(ctx, RootCmd, args)
			require.NoError(t, err)
			require.Equal(t, tc.noted, strings.Contains(stderr, note), stderr)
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

func TestHandOverRunnerListsEveryBlockerWithItsRemedy(t *testing.T) {
	deployment := ref.Ref(uuid.MustParse(handOverTestDeployment))
	refusal := dp.EnvironmentHandoffRefusal{Error: "environment_busy", Message: "deployment '" + handOverTestAnchor + "' is still executing"}
	refusal.Details.Blockers = []dp.EnvironmentHandoffBlocker{
		{Code: "environment_busy", Message: refusal.Message},
		{Code: "runner_stop_unproven", Message: "a prior state-writing Deployment has no Runner stop proof", DeploymentId: deployment},
		{Code: "outcome_unreconciled", Message: "failed plugin-dispatched Deployment may still have an active Runner", DeploymentId: deployment},
		{Code: "outcome_unreconciled", Message: "Environment observation may still own its state lock"},
		{Code: "state_configuration_differs", Message: "the Runners have different state configurations"},
	}
	_, ctx := newHandOverServer(t, http.StatusConflict, refusal)

	_, _, err := executeAndResetCommand(ctx, RootCmd, handOverArgs(noPromptFlag))
	require.EqualError(t, err, "hand-over of environment 'my-env' refused, nothing was recorded:\n"+
		"  - environment_busy: deployment '"+handOverTestAnchor+"' is still executing\n"+
		"  - runner_stop_unproven: a prior state-writing Deployment has no Runner stop proof (deployment "+handOverTestDeployment+")\n"+
		"    Once it has finished and its dispatch window has closed, attest it with --attest-legacy-writers-stopped.\n"+
		"  - outcome_unreconciled: failed plugin-dispatched Deployment may still have an active Runner (deployment "+handOverTestDeployment+")\n"+
		"    Acknowledge it with 'octl deployments acknowledge-outcome "+handOverTestDeployment+" --reason <text>'.\n"+
		"  - outcome_unreconciled: Environment observation may still own its state lock\n"+
		"  - state_configuration_differs: the Runners have different state configurations")
}

func TestHandOverRunnerExplainsFailedAnswers(t *testing.T) {
	outcomeUnknownMessage := "the outcome of the hand-over to Runner 'my-agent' is unknown: it is prepared and the Environment is fenced; repeating the hand-over, not as a dry run, finishes or clears it"
	outcomeUnknown := `{"error":"handoff_outcome_unknown","message":"` + outcomeUnknownMessage + `"}`
	fenced := "hand-over outcome unknown (handoff_outcome_unknown): " + outcomeUnknownMessage + ". The hand-over is prepared and environment 'my-env' is fenced: new deployments are refused or wait in its queue. Run the command without --dry-run to finish it, or to clear it if Core refuses"
	serverError := `{"error":"HTTP-500","message":"internal error"}`
	unknown := "It may be prepared, and then environment 'my-env' is fenced: new deployments are refused or wait in its queue. 'octl get environment-hand-over my-project my-env' shows it; repeat the command to finish the hand-over, or to clear it if Core refuses"
	for name, tc := range map[string]struct {
		status int
		body   string
		args   []string
		want   []string
	}{
		"outcome unknown":            {status: http.StatusServiceUnavailable, body: outcomeUnknown, args: []string{noPromptFlag}, want: []string{fenced}},
		"outcome unknown in dry run": {status: http.StatusServiceUnavailable, body: outcomeUnknown, args: []string{dryRunFlag}, want: []string{fenced}},
		"admission unavailable": {status: http.StatusServiceUnavailable, body: `{"error":"deployment_admission_unavailable","message":"Deployment admission is unavailable; retry after recovery"}`, args: []string{noPromptFlag},
			want: []string{"Core could not be asked (deployment_admission_unavailable): Deployment admission is unavailable; retry after recovery. Nothing was recorded; run the command again later"}},
		"server error": {status: http.StatusInternalServerError, body: serverError, args: []string{noPromptFlag},
			want: []string{"the outcome of the hand-over is unknown (status 500: " + serverError + "). " + unknown}},
		"connection dropped": {args: []string{noPromptFlag}, want: []string{"the outcome of the hand-over is unknown (", "EOF). " + unknown}},
		"server error in dry run": {status: http.StatusInternalServerError, body: serverError, args: []string{dryRunFlag},
			want: []string{"the dry run could not finish (status 500: " + serverError + "). A dry run records nothing; run it again later"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, ctx := newHandOverServer(t, tc.status, tc.body)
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

func TestGetEnvironmentHandOverPrintsTheRecord(t *testing.T) {
	record := handOverTestRecord()
	record.State, record.CoreEpoch = ref.Ref(dp.EnvironmentHandoffStatePrepared), nil
	_, ctx := newHandOverServer(t, http.StatusOK, record)

	stdout, _, err := executeAndResetCommand(ctx, RootCmd, []string{orgFlag, handOverTestOrg, testGetCmd, "environment-hand-over", testProjectId, testEnvId})
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(stdout), "\n")
	require.Len(t, lines, 2)
	require.Equal(t, []string{record.HandoffId.String(), "prepared", handOverTestFrom, handOverTestRunner, handOverTestAnchor}, strings.Fields(lines[1])[:5])
}

func TestGetEnvironmentHandOverSaysWhenThereIsNone(t *testing.T) {
	_, ctx := newHandOverServer(t, http.StatusNotFound, `{"error":"HTTP-404","message":"the Environment has no hand-over"}`)

	_, _, err := executeAndResetCommand(ctx, RootCmd, []string{orgFlag, handOverTestOrg, testGetCmd, "environment-hand-over", testProjectId, testEnvId})
	require.EqualError(t, err, "no hand-over found for environment 'my-env' in project 'my-project': the Environment has no hand-over")
}
