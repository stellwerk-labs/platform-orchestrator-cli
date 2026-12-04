package command

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	dp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-dp"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/printer"
)

const pipelineApplyPlanAction = "apply-plan"

func deploymentPipelineRequestKey(cmd *cobra.Command) (string, error) {
	key, _ := cmd.Flags().GetString("request-key")
	if strings.TrimSpace(key) == "" || len(key) > 128 || strings.ContainsAny(key, "\r\n") {
		return "", fmt.Errorf("--request-key must contain 1-128 characters without line breaks; reuse the same key and intent when retrying")
	}
	return key, nil
}

func deploymentPipelineSubject(cmd *cobra.Command) (string, error) {
	subject, _ := cmd.Flags().GetString("subject")
	decoded, err := hex.DecodeString(subject)
	if err != nil || len(decoded) != 32 || strings.ToLower(subject) != subject {
		return "", fmt.Errorf("--subject must be the exact 64-character lowercase hexadecimal subject from get deployment-pipeline")
	}
	return subject, nil
}

func deploymentPipelineIntent(cmd *cobra.Command, action string) (dp.DeploymentPipelineControlIntent, error) {
	intent := dp.DeploymentPipelineControlIntent{Action: dp.DeploymentPipelineControlIntentAction(action)}
	switch action {
	case "approve", "deny":
		subject, err := deploymentPipelineSubject(cmd)
		if err != nil {
			return intent, err
		}
		intent.Subject = &subject
	case "repair":
		step, _ := cmd.Flags().GetString("failed-step")
		revision, _ := cmd.Flags().GetInt64("revision")
		if strings.TrimSpace(step) == "" || len(step) > 128 || revision < 1 {
			return intent, fmt.Errorf("repair requires --failed-step and a positive --revision from get deployment-pipeline")
		}
		intent.FailedStep, intent.Revision = &step, &revision
	case "cancel":
	default:
		return intent, fmt.Errorf("unsupported pipeline control %q", action)
	}
	return intent, nil
}

func deploymentPipelineTarget(cmd *cobra.Command, value string) (string, uuid.UUID, error) {
	cmd.SilenceUsage = true
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return "", uuid.Nil, fmt.Errorf("deployment identity must be a nonzero UUID")
	}
	org, err := ShouldOrg(cmd.Context())
	return org, id, err
}

func deploymentPipelineStatus(status, expected int, body []byte) error {
	if status == expected {
		return nil
	}
	var refusal dp.Error
	if json.Unmarshal(body, &refusal) == nil && refusal.Error != "" {
		return fmt.Errorf("pipeline API returned HTTP %d (%s): %s", status, refusal.Error, refusal.Message)
	}
	return fmt.Errorf("pipeline API returned HTTP %d", status)
}

func writeDeploymentControlReceipt(cmd *cobra.Command, receipt *dp.DeploymentPipelineControlReceipt, deploymentID, controlID uuid.UUID, action string) error {
	if receipt == nil || receipt.Id == uuid.Nil || receipt.DeploymentId != deploymentID || controlID != uuid.Nil && receipt.Id != controlID || action != "" && string(receipt.Action) != action {
		return fmt.Errorf("pipeline API returned an invalid control receipt")
	}
	switch receipt.Status {
	case "pending":
		if receipt.Result != nil {
			return fmt.Errorf("pending control receipt unexpectedly contains a result")
		}
		if _, err := fmt.Fprintln(cmd.ErrOrStderr(), "Request accepted, awaiting site confirmation. Expiry or silence does not establish refusal or stopped effects."); err != nil {
			return err
		}
	case "resolved":
		result := receipt.Result
		if result == nil || result.ControlId != receipt.Id || result.RolloutId != deploymentID || result.Version != dp.StellwerkPipelineControlResultv1 || result.Outcome != dp.Applied && result.Outcome != dp.Refused {
			return fmt.Errorf("pipeline API returned an invalid resolved control result")
		}
	default:
		return fmt.Errorf("pipeline API returned an unknown control status")
	}
	if err := writePipelineOutput(cmd, receipt); err != nil {
		return err
	}
	if receipt.Result != nil && receipt.Result.Outcome == dp.Refused {
		return fmt.Errorf("site refused pipeline control (%s); read deployment progress before another decision", receipt.Result.Code)
	}
	return nil
}

func submitDeploymentPipelineControl(cmd *cobra.Command, args []string, action string) error {
	cmd.SilenceUsage = true
	key, err := deploymentPipelineRequestKey(cmd)
	if err != nil {
		return err
	}
	intent, err := deploymentPipelineIntent(cmd, action)
	if err != nil {
		return err
	}
	org, id, err := deploymentPipelineTarget(cmd, args[0])
	if err != nil {
		return err
	}
	response, err := MustDpClient(cmd.Context()).CreateDeploymentPipelineControlWithResponse(cmd.Context(), org, id, &dp.CreateDeploymentPipelineControlParams{IdempotencyKey: key}, intent)
	if err != nil {
		return fmt.Errorf("pipeline control is unconfirmed: %w; retry the same intent with --request-key %q", err, key)
	}
	if err := deploymentPipelineStatus(response.StatusCode(), http.StatusAccepted, response.Body); err != nil {
		return err
	}
	return writeDeploymentControlReceipt(cmd, response.JSON202, id, uuid.Nil, action)
}

func getDeploymentPipeline(cmd *cobra.Command, args []string) error {
	org, id, err := deploymentPipelineTarget(cmd, args[0])
	if err != nil {
		return err
	}
	response, err := MustDpClient(cmd.Context()).GetDeploymentPipelineWithResponse(cmd.Context(), org, id)
	if err != nil {
		return err
	}
	if err := deploymentPipelineStatus(response.StatusCode(), http.StatusOK, response.Body); err != nil {
		return err
	}
	if response.JSON200 == nil {
		return fmt.Errorf("pipeline API returned no execution")
	}
	return writePipelineOutput(cmd, response.JSON200)
}

func getDeploymentPipelineControl(cmd *cobra.Command, args []string) error {
	org, id, err := deploymentPipelineTarget(cmd, args[0])
	if err != nil {
		return err
	}
	control, err := uuid.Parse(args[1])
	if err != nil || control == uuid.Nil {
		return fmt.Errorf("control identity must be a nonzero UUID")
	}
	response, err := MustDpClient(cmd.Context()).GetDeploymentPipelineControlWithResponse(cmd.Context(), org, id, control)
	if err != nil {
		return err
	}
	if err := deploymentPipelineStatus(response.StatusCode(), http.StatusOK, response.Body); err != nil {
		return err
	}
	return writeDeploymentControlReceipt(cmd, response.JSON200, id, control, "")
}

func deploymentPipelinePlanAction(cmd *cobra.Command, args []string, apply bool) error {
	cmd.SilenceUsage = true
	key, err := deploymentPipelineRequestKey(cmd)
	if err != nil {
		return err
	}
	var subject string
	if apply {
		if subject, err = deploymentPipelineSubject(cmd); err != nil {
			return err
		}
	}
	org, id, err := deploymentPipelineTarget(cmd, args[0])
	if err != nil {
		return err
	}
	client := MustDpClient(cmd.Context())
	var result *dp.DeploymentPipelineActionResponse
	var status int
	var body []byte
	if apply {
		response, callErr := client.ApplyDeploymentPipelinePlanWithResponse(cmd.Context(), org, id, &dp.ApplyDeploymentPipelinePlanParams{IdempotencyKey: key}, dp.ApplyDeploymentPipelinePlanJSONRequestBody{Subject: subject})
		err = callErr
		if response != nil {
			status, body, result = response.StatusCode(), response.Body, response.JSON201
		}
	} else {
		response, callErr := client.ReplanDeploymentPipelinePlanWithResponse(cmd.Context(), org, id, &dp.ReplanDeploymentPipelinePlanParams{IdempotencyKey: key}, dp.ReplanDeploymentPipelinePlanJSONRequestBody{})
		err = callErr
		if response != nil {
			status, body, result = response.StatusCode(), response.Body, response.JSON201
		}
	}
	if err != nil {
		return fmt.Errorf("plan action is unconfirmed: %w; retry the same intent with --request-key %q", err, key)
	}
	if err := deploymentPipelineStatus(status, http.StatusCreated, body); err != nil {
		return err
	}
	if result == nil || result.Id == uuid.Nil {
		return fmt.Errorf("pipeline API returned no created deployment identity")
	}
	return writePipelineOutput(cmd, result)
}

func init() {
	for _, action := range []string{"approve", "deny", "cancel", "repair"} {
		cmd := &cobra.Command{
			Use: action + " <deployment-id>", Short: "Request pipeline " + action + " for an accepted native deployment",
			Long: "Queue a signed pipeline control. Acceptance is not site confirmation or a stopped process.\nReuse the same --request-key and intent after a lost response. Read the receipt with get deployment-control.",
			Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
				return submitDeploymentPipelineControl(cmd, args, action)
			},
		}
		cmd.Flags().String("request-key", "", "Stable idempotency key (1-128 characters); reuse unchanged when retrying")
		cmd.Flags().String(printer.OutputFormatFlag, "json", "Output format: json or yaml")
		if action == "approve" || action == "deny" {
			cmd.Flags().String("subject", "", "Exact reviewed subject from get deployment-pipeline")
		}
		if action == "repair" {
			cmd.Flags().String("failed-step", "", "Exact failed_step from get deployment-pipeline")
			cmd.Flags().Int64("revision", 0, "Exact progress revision of the failed step occurrence")
		}
		DeploymentsCmd.AddCommand(cmd)
	}
	for _, item := range []struct {
		use, description string
		args             int
		run              func(*cobra.Command, []string) error
	}{
		{"deployment-pipeline <deployment-id>", "Read pipeline progress, exact approval subject and saved Plan eligibility", 1, getDeploymentPipeline},
		{"deployment-control <deployment-id> <control-id>", "Read a retained pending or resolved pipeline control receipt", 2, getDeploymentPipelineControl},
	} {
		cmd := &cobra.Command{Use: item.use, Short: item.description, Args: cobra.ExactArgs(item.args), RunE: item.run}
		cmd.Flags().String(printer.OutputFormatFlag, "json", "Output format: json or yaml")
		GetCmd.AddCommand(cmd)
	}
	for _, action := range []string{pipelineApplyPlanAction, "replan"} {
		apply := action == pipelineApplyPlanAction
		cmd := &cobra.Command{Use: action + " <deployment-id>", Short: "Create a deployment from a retained manual Plan (" + action + ")", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error { return deploymentPipelinePlanAction(cmd, args, apply) }}
		cmd.Flags().String("request-key", "", "Stable idempotency key (1-128 characters); reuse unchanged when retrying")
		cmd.Flags().String(printer.OutputFormatFlag, "json", "Output format: json or yaml")
		if apply {
			cmd.Flags().String("subject", "", "Exact saved Plan subject from get deployment-pipeline")
		}
		DeploymentsCmd.AddCommand(cmd)
	}
}
