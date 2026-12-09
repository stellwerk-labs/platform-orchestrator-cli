package command

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pkg/errors"
)

// pluginToolTimeout bounds every kubectl and helm call that brings no bound
// of its own. It is a variable so that a test need not wait that long.
var pluginToolTimeout = 2 * time.Minute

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
	if _, bounded := ctx.Deadline(); !bounded {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, pluginToolTimeout)
		defer cancel()
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...) //nolint:gosec // G204: kubectl or helm with arguments built from the operator's own plan
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.Env = withoutHelmClusterSettings(os.Environ())
	// A program that is cut off may leave children that hold its output.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if ctx.Err() != nil {
		return toolResult{}, errors.Wrapf(ctx.Err(), "%s %s", name, strings.Join(args, " "))
	}
	result := toolResult{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		result.exitCode = exit.ExitCode()
		return result, nil
	}
	return result, errors.Wrapf(err, "failed to run %s", name)
}

// withoutHelmClusterSettings drops HELM_KUBE* (API server, token, CA,
// context and so on): helm would let them override the kube context the
// plan names and whose cluster apply verified. kubectl does not read them.
func withoutHelmClusterSettings(environment []string) []string {
	return slices.DeleteFunc(environment, func(variable string) bool { return strings.HasPrefix(variable, "HELM_KUBE") })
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

// within returns the site for a call that may take up to d.
func (c pluginSite) within(d time.Duration) (pluginSite, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(c.ctx, d)
	return pluginSite{ctx: ctx, kubeContext: c.kubeContext}, cancel
}

func (c pluginSite) helm(args ...string) (string, error) {
	return toolOutput(c.ctx, "helm", append([]string{"--kube-context", c.kubeContext}, args...)...)
}

// helmRelease is what 'helm list' tells about a release. Chart is
// <chart name>-<chart version>.
type helmRelease struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Chart  string `json:"chart"`
}

// helmListAnyState makes 'helm list' show a release in every state. Helm 3
// hides all but deployed and failed releases without --all; Helm 4 shows them
// all and no longer knows that flag. Both know the flag of each state.
var helmListAnyState = []string{"--deployed", "--failed", "--pending", "--superseded", "--uninstalled", "--uninstalling"}

// release returns the Helm release of that name in the namespace, in any
// state, or nil when there is none.
func (c pluginSite) release(namespace, name string) (*helmRelease, error) {
	args := append([]string{"list"}, helmListAnyState...)
	out, err := c.helm(append(args, "-n", namespace, "--filter", "^"+regexp.QuoteMeta(name)+"$", "-o", "json")...)
	if err != nil {
		return nil, err
	}
	var releases []helmRelease
	if err := json.Unmarshal([]byte(out), &releases); err != nil {
		return nil, errors.Wrap(err, "helm list answered no JSON")
	}
	for _, release := range releases {
		if release.Name == name {
			return &release, nil
		}
	}
	return nil, nil
}

// kubectlJSON decodes the JSON form of what a kubectl call reads.
func (c pluginSite) kubectlJSON(into any, args ...string) error {
	out, err := c.kubectl(append(args, "-o", "json")...)
	if err != nil {
		return err
	}
	return errors.Wrapf(json.Unmarshal([]byte(out), into), "kubectl %s answered no JSON", strings.Join(args, " "))
}
