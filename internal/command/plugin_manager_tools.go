package command

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"

	"github.com/pkg/errors"
)

// toolResult is what an external program left behind.
type toolResult struct {
	stdout, stderr string
	exitCode       int
}

// runTool is the only place the Plugin Manager commands start another
// program. kubectl and helm are found on PATH and bring the operator's own
// cluster access with them. Arguments must never carry a secret: every user
// of the machine can read them.
func runTool(ctx context.Context, name string, args ...string) (toolResult, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: kubectl or helm with arguments built from the operator's own plan
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	result := toolResult{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.exitCode = exit.ExitCode()
		return result, nil
	}
	return result, errors.Wrapf(err, "failed to run %s", name)
}

// toolOutput returns what the program printed. A failure names the exact
// call and the program's own last word, so the operator can repeat it.
func toolOutput(ctx context.Context, name string, args ...string) (string, error) {
	result, err := runTool(ctx, name, args...)
	if err != nil {
		return "", err
	}
	if result.exitCode != 0 {
		lines := strings.Split(strings.TrimSpace(result.stderr), "\n")
		return "", errors.Errorf("%s %s: %s", name, strings.Join(args, " "), lines[len(lines)-1])
	}
	return result.stdout, nil
}

// pluginSite runs kubectl and helm against one named kube context. The context
// is always passed explicitly: a plan must not act on whatever context the
// shell has selected when it is applied.
type pluginSite struct {
	ctx         context.Context
	kubeContext string
}

func (c pluginSite) kubectl(args ...string) (string, error) {
	return toolOutput(c.ctx, "kubectl", append([]string{"--context", c.kubeContext}, args...)...)
}

func (c pluginSite) helm(args ...string) (string, error) {
	return toolOutput(c.ctx, "helm", append([]string{"--kube-context", c.kubeContext}, args...)...)
}

// kubectlJSON decodes the JSON form of what a kubectl call reads.
func (c pluginSite) kubectlJSON(into any, args ...string) error {
	out, err := c.kubectl(append(args, "-o", "json")...)
	if err != nil {
		return err
	}
	return errors.Wrapf(json.Unmarshal([]byte(out), into), "kubectl %s answered no JSON", strings.Join(args, " "))
}
