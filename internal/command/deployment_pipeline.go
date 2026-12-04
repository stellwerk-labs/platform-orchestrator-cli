package command

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/cobra"
	"github.com/stellwerk-labs/platform-orchestrator-cli/clients/pipelines"
	dp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-dp"
)

const deployCmdPipelineVersionFlag = "pipeline-version"

var builtinPipelineID = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

func deploymentPipelineFromFlag(cmd *cobra.Command, org, project string) (*dp.DeploymentPipelineSelection, error) {
	if cmd.Flags().Lookup(deployCmdPipelineVersionFlag) == nil {
		return nil, nil
	}
	value, _ := cmd.Flags().GetString(deployCmdPipelineVersionFlag)
	if value == "" && !cmd.Flags().Changed(deployCmdPipelineVersionFlag) {
		return nil, nil
	}
	if builtin, version, found := strings.Cut(value, "@"); found {
		number, err := strconv.Atoi(version)
		if !builtinPipelineID.MatchString(builtin) || err != nil || number < 1 {
			return nil, fmt.Errorf("--pipeline-version must be a published version UUID or builtin ID@VERSION with a positive version (for example default@1)")
		}
		if _, err := uuid.Parse(builtin); err == nil {
			return nil, fmt.Errorf("published pipeline versions use their UUID without @VERSION")
		}
		return &dp.DeploymentPipelineSelection{Id: builtin, Version: number}, nil
	}
	id, err := uuid.Parse(value)
	if err != nil || id == uuid.Nil {
		return nil, fmt.Errorf("--pipeline-version must be a published version UUID or builtin ID@VERSION (for example default@1)")
	}
	target := pipelineCommandTarget{client: MustPipelineClient(cmd.Context()), org: org, project: project, id: id}
	published, err := target.readPublished(cmd)
	if err != nil {
		return nil, err
	}
	return publishedDeploymentSelection(*published, id, project)
}

func publishedDeploymentSelection(published pipelines.PublishedPipelineVersion, id uuid.UUID, project string) (*dp.DeploymentPipelineSelection, error) {
	if published.Id != id || published.ProjectId != project || published.Version < 1 {
		return nil, fmt.Errorf("published pipeline identity does not match the selected project/version")
	}
	if published.RetiredAt != nil {
		return nil, fmt.Errorf("selected pipeline version is retired; choose an allowed published version")
	}
	// The normal DP selector is {id,version}; plugin/Core {version_id,digest} is a different contract.
	return &dp.DeploymentPipelineSelection{Id: id.String(), Version: published.Version}, nil
}

func init() {
	for _, cmd := range []*cobra.Command{DeployCmd, RollbackCmd, ScoreDeployCmd} {
		cmd.Flags().String(deployCmdPipelineVersionFlag, "", "Published version UUID or builtin ID@VERSION (for example default@1); omission uses the server's directional default")
	}
}
