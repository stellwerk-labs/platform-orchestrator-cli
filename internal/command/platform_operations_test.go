package command

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPluginWorkloadBindingRevocationHTTP(t *testing.T) {
	id := uuid.NewString()
	for _, status := range []int{http.StatusNoContent, http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			requests := 0
			ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
				requests++
				assert.Equal(t, http.MethodDelete, r.Method)
				assert.Equal(t, "/plugin-workload-bindings/"+id, r.URL.Path)
				assert.Equal(t, "Bearer pipeline-fixture-token", r.Header.Get("Authorization"))
				w.WriteHeader(status)
			})
			output, messages, err := executeAndResetCommand(ctx, RootCmd, []string{"delete", "plugin-workload-binding", id})
			require.Empty(t, output)
			assert.Equal(t, 1, requests)
			if status == http.StatusNoContent {
				require.NoError(t, err)
				require.Contains(t, messages, "revoked with its issued tokens")
				require.Contains(t, messages, "principal is retained")
			} else {
				require.Error(t, err)
				require.NotContains(t, messages, "revoked")
			}
		})
	}
}

func TestJobRunnerRetirementPreviewHTTP(t *testing.T) {
	ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/platform-settings/job-runners", r.URL.Path)
		assert.Equal(t, "Bearer pipeline-fixture-token", r.Header.Get("Authorization"))
		writePipelineHTTP(t, w, http.StatusOK, map[string]any{"organizations": []any{
			map[string]any{"org_id": "example", "job_runners": []any{map[string]any{"id": "legacy", "type": "kubernetes-agent", "environments": 1}}, "environments": []any{map[string]any{"project_id": "project", "env_id": "environment", "runner_id": nil}}},
		}, "truncated": true})
	})
	output, _, err := executeAndResetCommand(ctx, RootCmd, []string{"get", "job-runner-retirement"})
	require.NoError(t, err)
	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(output), &result))
	assert.Equal(t, true, result["truncated"])
	require.Len(t, result["organizations"], 1)
	org := result["organizations"].([]any)[0].(map[string]any)
	assert.Equal(t, "example", org["org_id"])
	env := org["environments"].([]any)[0].(map[string]any)
	require.Contains(t, env, "runner_id")
	require.Nil(t, env["runner_id"])
}

func TestJobRunnerRetirementRefusalHTTP(t *testing.T) {
	ctx, _ := pipelineHTTPContext(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	output, _, err := executeAndResetCommand(ctx, RootCmd, []string{"get", "job-runner-retirement"})
	require.ErrorContains(t, err, "platform_settings_read")
	require.Empty(t, output)
}
