package command

import (
	"fmt"
	"net/http"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/printer"
)

func getJobRunnerRetirement(cmd *cobra.Command, _ []string) error {
	cmd.SilenceUsage = true
	response, err := MustSettingsClient(cmd.Context()).ReadJobRunnerRetirementWithResponse(cmd.Context())
	if err != nil {
		return err
	}
	if response.StatusCode() != http.StatusOK || response.JSON200 == nil {
		return fmt.Errorf("job Runner retirement preview returned HTTP %d; a user with platform_settings_read is required", response.StatusCode())
	}
	return writePipelineOutput(cmd, response.JSON200)
}

func deletePluginWorkloadBinding(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	id, err := uuid.Parse(args[0])
	if err != nil || id == uuid.Nil {
		return fmt.Errorf("workload binding identity must be a nonzero UUID")
	}
	response, err := MustIamClient(cmd.Context()).DeletePluginWorkloadBindingWithResponse(cmd.Context(), id)
	if err != nil {
		return err
	}
	if response.StatusCode() != http.StatusNoContent {
		return iamRefusal("revoke the plugin workload binding", response.StatusCode(), response.Body)
	}
	_, err = fmt.Fprintf(cmd.ErrOrStderr(), "Workload binding %s revoked with its issued tokens. The principal is retained.\n", id)
	return err
}

func init() {
	preview := &cobra.Command{Use: "job-runner-retirement", Short: "Preview job Runners and environments requiring hand-over across organizations", Args: cobra.NoArgs, RunE: getJobRunnerRetirement}
	preview.Flags().String(printer.OutputFormatFlag, "json", "Output format: json or yaml")
	GetCmd.AddCommand(preview)
	remove := &cobra.Command{
		Use: "plugin-workload-binding <binding-id>", Short: "Revoke the named IAM workload binding and its issued tokens",
		Long: "Revoke the explicit IAM workload binding, for example after purging a plugin installation.\nRequires plugin_workload_binding_write. The principal is retained; plugin purge does not call this automatically.",
		Args: cobra.ExactArgs(1), RunE: deletePluginWorkloadBinding,
	}
	DeleteCmd.AddCommand(remove)
}
