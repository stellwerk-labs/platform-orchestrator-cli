package command

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"

	dp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-dp"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/printer"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/ref"
)

const (
	handOverRunnerFlag = "runner"
	handOverAttestFlag = "attest-legacy-writers-stopped"

	errorCodeDeploymentAdmissionUnavailable = "deployment_admission_unavailable"
	errorCodeHandoffOutcomeUnknown          = "handoff_outcome_unknown"
	errorCodeRunnerStopUnproven             = "runner_stop_unproven"
)

// EnvironmentsCmd groups actions on Environments. Reading and changing their
// fields stays under 'octl get' and 'octl update'.
var EnvironmentsCmd = &cobra.Command{
	Use:   "environments",
	Short: "Act on environments",
	PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
		output, _ := cmd.Flags().GetString(printer.OutputFormatFlag)
		ctx, err := withPrinter(cmd.Context(), output, []string{printer.JsonPrinterType, printer.YamlPrinterType})
		if err != nil {
			return err
		}
		cmd.SetContext(ctx)
		return nil
	},
}

var HandOverEnvironmentRunner = &cobra.Command{
	Use:   "hand-over-runner <project-id> <environment-id> --runner <runner-id> --reason <text>",
	Args:  cobra.ExactArgs(2),
	Short: "Hand an environment over from its job Runner to a Native Runner, irreversibly",
	Long: `Hand an environment over from its job Runner to a Native Runner (agent).

A Native Runner cannot deploy an environment that a job Runner deployed. The hand-over moves the environment to one
Native Runner registration on the same state configuration and restarts its custody chain at the environment's current
state deployment. No state moves and no history is rewritten.

The hand-over cannot be undone. There is no hand-back and at most one hand-over per environment. Afterwards the
environment deploys only through the target Runner, never again through a job Runner, and it stays bound to the
target's current registration and state configuration for good: registering the agent again, which issues a new
Runner UUID, or changing its state configuration leaves the environment undeployable, and a second hand-over is
refused.

Check first:

  1. With the agent's own access, confirm that the environment's state is there and current. Nothing notices empty
     state: an agent that finds none creates every resource again and leaves the existing ones behind. The checks
     compare the state configuration (Kubernetes namespace, or bucket and path prefix), not the cluster, account or
     credentials the agent uses, and they compare the job Runner's configuration as it is now, not as its last
     deployment used it. The state is the secret tfstate-default-<environment uuid> in the namespace (Kubernetes),
     <path prefix>/<environment uuid>.tfstate (S3), <path prefix>/<environment uuid>/default.tfstate (GCS) or
     <path prefix>/<environment uuid>/terraform.tfstate (Azure), and its resources must be those of the job Runner's
     last successful deployment. 'octl get environment <project-id> <environment-id> -o yaml' shows the uuid.
  2. Point the Runner rules at the target: they must select exactly it.
  3. Run the command with --dry-run and repeat it until it passes. Nothing is recorded; a refusal lists the Data
     Plane's blockers but only Core's first failed precondition, so clearing one can reveal the next.

Handing over needs runner_write on the organization and a user: organization tokens are refused.
runner_stop_unproven, an earlier deployment without Runner stop proof, is covered by --attest-legacy-writers-stopped
once that deployment has finished and its dispatch window has closed. Attesting also needs
deployment.outcome.acknowledge on the environment, and the hand-over records which deployments were attested.
outcome_unreconciled on a deployment, an unknown outcome that fences the environment, needs
'octl deployments acknowledge-outcome'.

A real run asks for confirmation unless --no-prompt is given; a dry run never does. A hand-over answered with
handoff_outcome_unknown stays prepared and fences the environment: new deployments are refused or wait in its queue.
'octl get environment-hand-over <project-id> <environment-id>' shows the hand-over and its state. Running the command
again without --dry-run, by anyone allowed to hand over, finishes it or, if Core refuses, clears it. A repetition uses
the recorded request, so its own --reason is ignored.

Examples:

$ octl environments hand-over-runner my-project my-env --runner my-agent --reason "move to the agent" --dry-run
$ octl environments hand-over-runner my-project my-env --runner my-agent --reason "move to the agent"
`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		orgId, err := ShouldOrg(cmd.Context())
		if err != nil {
			return err
		}
		projectId, envId := args[0], args[1]
		runnerId, _ := cmd.Flags().GetString(handOverRunnerFlag)
		reason, _ := cmd.Flags().GetString(reasonFlag)
		attest, _ := cmd.Flags().GetBool(handOverAttestFlag)
		dryRun, _ := cmd.Flags().GetBool(deployCmdDryRunFlag)

		if noPrompt, _ := cmd.Flags().GetBool(deployCmdNoPromptFlag); !dryRun && !noPrompt {
			changedMessageF("This hand-over cannot be undone; check it with --%s first. Are you sure you want to hand over environment '%s' in project '%s' to Runner '%s'?", deployCmdDryRunFlag, envId, projectId, runnerId)
			if err := PromptTextAndEnterToContinue(cmd.Context(), cmd.InOrStdin(), projectId+"/"+envId); err != nil {
				return err
			}
		}

		r, err := MustDpClient(cmd.Context()).HandOverEnvironmentRunnerWithResponse(cmd.Context(), orgId, projectId, envId, dp.EnvironmentHandoffRequest{
			RunnerId: runnerId, Reason: reason, AttestLegacyWritersStopped: ref.Ref(attest), DryRun: ref.Ref(dryRun),
		})
		switch {
		case err != nil:
			return handOverUnknownError(projectId, envId, dryRun, err.Error())
		case r.JSON503 != nil && r.JSON503.Error == errorCodeDeploymentAdmissionUnavailable:
			return errors.Errorf("Core could not be asked (%s): %s. Nothing was recorded; run the command again later", r.JSON503.Error, r.JSON503.Message)
		case r.JSON503 != nil && r.JSON503.Error == errorCodeHandoffOutcomeUnknown:
			return errors.Errorf("hand-over outcome unknown (%s): %s. The hand-over is prepared and environment '%s' is fenced: new deployments are refused or wait in its queue. Run the command without --%s to finish it, or to clear it if Core refuses", r.JSON503.Error, r.JSON503.Message, envId, deployCmdDryRunFlag)
		case r.StatusCode() >= http.StatusInternalServerError:
			return handOverUnknownError(projectId, envId, dryRun, fmt.Sprintf("status %d: %s", r.StatusCode(), string(r.Body)))
		case r.StatusCode() == http.StatusConflict && r.JSON409 != nil:
			return handOverRefusalError(envId, *r.JSON409)
		}
		handoff := r.JSON201
		if r.StatusCode() == http.StatusOK {
			handoff = r.JSON200
		}
		if handoff == nil {
			return errors.Errorf("unexpected status code %d when handing over environment: %s", r.StatusCode(), string(r.Body))
		}
		reportHandOver(projectId, envId, *handoff)
		if strings.TrimSpace(reason) != handoff.Reason {
			changedMessageF("The hand-over keeps its recorded reason '%s'; this command's --%s was not recorded.", handoff.Reason, reasonFlag)
		}
		return MustPrinter(cmd.Context()).Write(cmd.OutOrStdout(), *handoff)
	},
}

var GetEnvironmentHandOver = &cobra.Command{
	Use:   "environment-hand-over <project-id> <environment-id>",
	Args:  cobra.ExactArgs(2),
	Short: "Get the hand-over of an environment to a Native Runner",
	Long: `Get the hand-over of an environment to a Native Runner.

With state prepared, the environment is fenced: new deployments are refused or wait in its queue until the hand-over
to its Runner is run again without --dry-run with 'octl environments hand-over-runner', which finishes it or, if
Core refuses, clears it. With state committed, the environment deploys only through that Runner. Fails when the
environment does not exist or has no hand-over.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		orgId, err := ShouldOrg(cmd.Context())
		if err != nil {
			return err
		}
		projectId, envId := args[0], args[1]
		if r, err := MustDpClient(cmd.Context()).GetEnvironmentRunnerHandoffWithResponse(cmd.Context(), orgId, projectId, envId); err != nil {
			return errors.Wrap(err, "failed to get environment hand-over")
		} else if r.StatusCode() == http.StatusNotFound && r.JSON404 != nil {
			return errors.Errorf("no hand-over found for environment '%s' in project '%s': %s", envId, projectId, r.JSON404.Message)
		} else if r.StatusCode() != http.StatusOK || r.JSON200 == nil {
			return errors.Errorf("unexpected status code %d when getting environment hand-over: %s", r.StatusCode(), string(r.Body))
		} else {
			return MustPrinter(cmd.Context()).Write(cmd.OutOrStdout(), *r.JSON200)
		}
	},
}

// reportHandOver says what an accepted hand-over means for the environment.
func reportHandOver(projectId, envId string, h dp.EnvironmentHandoff) {
	continues := "with no state deployment to continue from"
	if h.AnchorDeploymentId != nil {
		continues = "continuing from state deployment " + h.AnchorDeploymentId.String()
	}
	switch {
	case h.Replayed:
		successMessageF("Environment '%s' in project '%s' was already handed over to Runner '%s' (state %s); nothing changed.", envId, projectId, h.RunnerId, ref.DerefOr(h.State, ""))
	case h.DryRun && ref.DerefOr(h.State, "") == dp.EnvironmentHandoffStatePrepared:
		changedMessageF("Dry run: a hand-over of environment '%s' in project '%s' to Runner '%s' is already prepared (state %s), and the environment is fenced: new deployments are refused or wait in its queue. Core would commit it now. Run the command without --%s to finish it, or to clear it if Core refuses.", envId, projectId, h.RunnerId, *h.State, deployCmdDryRunFlag)
	case h.DryRun:
		successMessageF("Dry run passed: environment '%s' in project '%s' can be handed over from Runner '%s' to Runner '%s', %s. Nothing was recorded.", envId, projectId, h.FromRunnerId, h.RunnerId, continues)
	default:
		successMessageF("Environment '%s' in project '%s' handed over from Runner '%s' to Runner '%s' (state %s), %s. It deploys only through '%s' from now on.", envId, projectId, h.FromRunnerId, h.RunnerId, ref.DerefOr(h.State, ""), continues, h.RunnerId)
	}
}

// handOverRefusalError lists every blocker of a refused hand-over, the Data
// Plane's in check order, then Core's first failed precondition, and names the
// command that removes a blocker where the CLI has one.
func handOverRefusalError(envId string, refusal dp.EnvironmentHandoffRefusal) error {
	var message strings.Builder
	fmt.Fprintf(&message, "hand-over of environment '%s' refused, nothing was recorded:", envId)
	for _, blocker := range refusal.Details.Blockers {
		fmt.Fprintf(&message, "\n  - %s: %s", blocker.Code, blocker.Message)
		if blocker.DeploymentId != nil {
			fmt.Fprintf(&message, " (deployment %s)", *blocker.DeploymentId)
		}
		switch {
		case blocker.Code == errorCodeRunnerStopUnproven:
			fmt.Fprintf(&message, "\n    Once it has finished and its dispatch window has closed, attest it with --%s.", handOverAttestFlag)
		case blocker.Code == errorCodeOutcomeUnreconciled && blocker.DeploymentId != nil:
			fmt.Fprintf(&message, "\n    Acknowledge it with 'octl deployments acknowledge-outcome %s --%s <text>'.", *blocker.DeploymentId, reasonFlag)
		}
	}
	return errors.New(message.String())
}

// handOverUnknownError explains a hand-over whose answer never arrived or
// carries no known code. A dry run records nothing, but a real run may have
// prepared the hand-over, which fences the environment until it is repeated.
func handOverUnknownError(projectId, envId string, dryRun bool, cause string) error {
	if dryRun {
		return errors.Errorf("the dry run could not finish (%s). A dry run records nothing; run it again later", cause)
	}
	return errors.Errorf("the outcome of the hand-over is unknown (%s). It may be prepared, and then environment '%s' is fenced: new deployments are refused or wait in its queue. 'octl get environment-hand-over %s %s' shows it; repeat the command to finish the hand-over, or to clear it if Core refuses", cause, envId, projectId, envId)
}

func init() {
	printer.SetupSingleOutputFormatFlag(EnvironmentsCmd.PersistentFlags())
	HandOverEnvironmentRunner.Flags().String(handOverRunnerFlag, "", "ID of the Native Runner that takes over the environment")
	_ = HandOverEnvironmentRunner.MarkFlagRequired(handOverRunnerFlag)
	HandOverEnvironmentRunner.Flags().String(reasonFlag, "", "Why the environment is handed over, recorded with the hand-over")
	_ = HandOverEnvironmentRunner.MarkFlagRequired(reasonFlag)
	HandOverEnvironmentRunner.Flags().Bool(handOverAttestFlag, false, "Attest that every earlier terminal deployment without Runner stop proof has stopped (needs deployment.outcome.acknowledge)")
	HandOverEnvironmentRunner.Flags().Bool(deployCmdDryRunFlag, false, "Check the hand-over on the Data Plane and in Core and record nothing")
	HandOverEnvironmentRunner.Flags().Bool(deployCmdNoPromptFlag, false, "Do not prompt for confirmation")
	EnvironmentsCmd.AddCommand(HandOverEnvironmentRunner)
	RootCmd.AddCommand(EnvironmentsCmd)
	GetCmd.AddCommand(GetEnvironmentHandOver)
}
