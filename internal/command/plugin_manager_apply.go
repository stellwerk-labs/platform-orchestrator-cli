package command

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pkg/errors"
	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
	"github.com/stellwerk-labs/platform-orchestrator-cli/internal/printer"
)

const (
	pluginApplySkipCheckFlag     = "skip-check"
	pluginApplyValuesOutFlag     = "values-out"
	pluginApplyCreateCheckerFlag = "create-admission-checker"
	pluginApplyCheckerTokenFlag  = "checker-token-out"

	// How long the migration Job and the rollout may take, as the plugin
	// charts document.
	pluginMigrationTimeout = 15 * time.Minute
	pluginRolloutTimeout   = 10 * time.Minute
	// How long one 'helm upgrade' may take: Helm waits for the chart's
	// hooks, by default up to five minutes.
	pluginHelmPhaseTimeout = 10 * time.Minute
	// How often the migration Job is read while it runs.
	pluginMigrationPoll = 5 * time.Second
)

// licenceRequest is what the operator sends to get the plugin licensed.
type licenceRequest struct {
	PluginID         string `json:"plugin_id"`
	InstallationUUID string `json:"installation_uuid"`
	Note             string `json:"note"`
}

var ApplyPluginInstallation = &cobra.Command{
	Use:   "apply <plan-file>",
	Args:  cobra.ExactArgs(1),
	Short: "Install a plugin as its reviewed plan says: register, install, identities, Helm phases, activate",
	Long: `Install a plugin as the reviewed plan of 'plan' says:

  1. register the package from the chart's registration manifest and, when the plan says the chart ships one
     (plugin.hasPluginManifest), with its plugin manifest; a package registered without it gets it added,
  2. create the installation (Core assigns the installation UUID),
  3. create the installation's identities in IAM and record them,
  4. write the site values with the installation UUID to --` + pluginApplyValuesOutFlag + `: later 'helm upgrade's need them too,
  5. migrate: 'helm upgrade --install' with runtime.migration.enabled=true, then wait until the migration Job
     completes or fails; a failed Job, or one of other values, is deleted first and the phase runs again,
  6. start the runtime: 'helm upgrade' with the site values, then wait for the rollout,
  7. activate the installation.

Every step whose target state already holds is skipped, and each prints one line: done, skipped and why, or failed
with what to do. After a failure run the same command again: it continues where it stopped. An installation that is
already active is left alone: apply changes nothing while its release runs the plan's chart with the plan's values,
and refuses otherwise. Upgrading the chart or changing the values of a running plugin is done with Helm, as the
operations guide describes. Nothing is kept locally besides the site values and, with --` + pluginApplyCreateCheckerFlag + `,
the checker's token file.

The command refuses a plan written for another Core API URL or another cluster: the plan records the UID of the
cluster's kube-system namespace next to the kube context, and a context of the same name that reaches another cluster
is refused before anything else. It passes the plan's context to every kubectl and helm call and never uses the
current context. It runs the plan's preflight checks again and refuses while one fails; --` + pluginApplySkipCheckFlag + `
accepts a named failure, for example ` + checkCloudNativePG + ` with an external database. The checks ` + checkRelease + `,
` + checkInstallation + `, ` + checkBackendTLSSecret + ` and ` + checkUITLSSecret + ` cannot be skipped.

Before the checks it reads the plan strictly (an unknown or duplicate key refuses it), refuses a chart archive whose
SHA-256 is not the plan's, and validates the plan as 'plan' does before writing it: release and namespace must be
names Helm and Kubernetes accept, the fields derived from the chart, the release and the namespace must still derive
from them, and siteValues must not set the values apply sets or plan derives fields from:

  ` + strings.Join(pluginOwnedValues, "\n  ") + `

Plan again rather than edit these fields.

When the plan names no admission checker and Core records none, this is the first plugin of the Core. The command then
stops before it creates identities: the checker's token is shown once and has to be configured in the Data Plane.
With --` + pluginApplyCreateCheckerFlag + ` it creates the checker and writes that token only to --` + pluginApplyCheckerTokenFlag + `,
a new file of mode 0600. If IAM's answer to creating the checker is lost, the file is removed although IAM may hold the
checker: nobody has its token then. Delete that platform principal in IAM, named after the plugin, and run again.

The plan pins the chart archive by its SHA-256, and with it the plugin manifest the chart ships: apply registers
exactly the reviewed plugin manifest and deploys exactly the reviewed chart.

It ends with the licence request for the installation on standard output, as JSON. Import the licence Stellwerk sends
after that ('import-entitlements'): when the package brings licence trust (licenceTrust in the plan), Core verifies
licences against it only once the installation is active.`,
	Example: `  # Apply a reviewed plan.
  octl plugin-manager apply drift-plan.yaml --reason "Install Drift Detection"

  # First plugin of a Core: create the admission checker and keep its token in a file.
  octl plugin-manager apply drift-plan.yaml --reason "Install Drift Detection" \
    --create-admission-checker --checker-token-out admission-checker.token`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		apply, err := newPluginApply(cmd, args[0])
		if err != nil {
			return err
		}
		defer apply.close()
		if err := apply.run(); err != nil {
			return err
		}
		id := apply.installation.InstallationId.String()
		successMessageF("Installation %s of %s is active. Site values for later Helm upgrades: %s.", id, apply.plan.Plugin.ID, apply.valuesFile)
		infoMessageF("Licence request: send it to Stellwerk to license the installation.")
		return (&printer.JsonPrinter{}).Write(cmd.OutOrStdout(), licenceRequest{
			PluginID: apply.plan.Plugin.ID, InstallationUUID: id,
			Note: "A licence for single organisations also needs the UUID of each organisation.",
		})
	},
}

// pluginApply carries one run of 'apply' through its steps. Each step
// returns why it was skipped, or nothing when it did its work.
type pluginApply struct {
	cmd   *cobra.Command
	plan  installPlan
	chart pluginChart
	site  pluginSite
	w     *pluginManagerWriter
	// chartFile is the verified chart archive every Helm call deploys.
	chartFile string
	// installation is nil until Core records one for the plan's plugin.
	installation *cp.PluginInstallation
	valuesFile   string
	// values are the site values with the installation UUID.
	values map[string]any
}

// newPluginApply reads the plan and refuses it before anything changes: when
// it was written for another Core or cluster, or while a preflight check
// fails that the operator did not accept.
func newPluginApply(cmd *cobra.Command, planFile string) (*pluginApply, error) {
	plan, err := readInstallPlan(planFile)
	if err != nil {
		return nil, err
	}
	if configured := MustConfiguration(cmd.Context()).ApiUrl; plan.CoreAPIURL != configured {
		return nil, errors.Errorf("the plan was written for the Core at %s, but octl is configured for %s", plan.CoreAPIURL, configured)
	}
	a := &pluginApply{cmd: cmd, plan: plan, site: pluginSite{ctx: cmd.Context(), kubeContext: plan.KubeContext}}
	uid, err := a.site.clusterUID()
	if err != nil {
		return nil, err
	}
	if uid != plan.ClusterUID {
		return nil, errors.Errorf("the plan was written for the cluster whose kube-system namespace has UID %s, but kube context %s reaches the cluster with UID %s: "+
			"apply it with the kubeconfig the plan was written with, or plan again", plan.ClusterUID, plan.KubeContext, uid)
	}
	if a.chart, err = loadPluginChart(cmd.Context(), plan.Chart.Reference); err != nil {
		return nil, err
	}
	if a.chart.archiveSHA256 != plan.Chart.SHA256 {
		return nil, errors.Errorf("%s is not the chart archive the plan was written for: its SHA-256 is %s, not %s; plan again", plan.Chart.Reference, a.chart.archiveSHA256, plan.Chart.SHA256)
	}
	if err := plan.validate(a.chart); err != nil {
		return nil, err
	}
	if a.w, err = newPluginManagerWriter(cmd); err != nil {
		return nil, err
	}
	checks, err := siteChecks(a.site, plan, a.chart)
	if err != nil {
		return nil, err
	}
	existing, refusal := plannedInstallation(a.w.installations, plan)
	checks = append(checks, installationCheck(plan.Plugin.ID, existing, refusal))
	skip, _ := cmd.Flags().GetStringSlice(pluginApplySkipCheckFlag)
	if err := refuseFailedChecks(checks, skip); err != nil {
		return nil, err
	}
	a.installation = existing
	if existing != nil && existing.State == cp.PluginInstallationStateActive {
		if err := a.leaveRunningPlugin(); err != nil {
			return nil, err
		}
	}
	if a.valuesFile, _ = cmd.Flags().GetString(pluginApplyValuesOutFlag); a.valuesFile == "" {
		a.valuesFile = filepath.Join(filepath.Dir(planFile), plan.Release+"-site.yaml")
	}
	if a.chartFile, err = verifiedChartFile(a.chart); err != nil {
		return nil, err
	}
	return a, nil
}

// leaveRunningPlugin refuses to change an active installation: unless its
// release runs the plan's chart with the plan's values, apply would run the
// migration phase again, which can stop the running plugin. An upgrade or a
// configuration change is done with Helm, as the operations guide says.
func (a *pluginApply) leaveRunningPlugin() error {
	values, err := a.releaseValues()
	if err != nil {
		return err
	}
	deployed, err := a.deployedValues()
	if err != nil {
		return err
	}
	if !sameValues(deployed, values) {
		return errors.Errorf("installation %s of %s is active, but release %s does not run %s %s with the plan's values: changing the chart or the values of a running plugin "+
			"is an upgrade or a configuration change, which is done with Helm as the operations guide describes, not with apply", a.installation.InstallationId, a.plan.Plugin.ID,
			a.plan.Release, a.plan.Chart.Name, a.plan.Chart.Version)
	}
	return nil
}

// verifiedChartFile keeps the chart archive apply verified in a private
// directory: every Helm call deploys these bytes, whatever happens at the
// chart reference meanwhile.
func verifiedChartFile(chart pluginChart) (string, error) {
	dir, err := os.MkdirTemp("", "octl-verified-chart-")
	if err != nil {
		return "", errors.Wrap(err, "failed to keep the verified chart")
	}
	file := filepath.Join(dir, "chart.tgz")
	if err := os.WriteFile(file, chart.archive, 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return "", errors.Wrap(err, "failed to keep the verified chart")
	}
	return file, nil
}

func (a *pluginApply) close() { _ = os.RemoveAll(filepath.Dir(a.chartFile)) }

func readInstallPlan(path string) (installPlan, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // G304: the plan the operator named
	if err != nil {
		return installPlan{}, errors.Wrap(err, "failed to read the plan")
	}
	var plan installPlan
	if err := yaml.UnmarshalStrict(raw, &plan); err != nil {
		return installPlan{}, errors.Wrap(err, "the plan is not a plan of this octl (unknown or duplicate keys are refused)")
	}
	if plan.SchemaVersion != installPlanSchemaVersion {
		return installPlan{}, errors.Errorf("the plan has schema version %d, this octl applies version %d; plan again", plan.SchemaVersion, installPlanSchemaVersion)
	}
	return plan, nil
}

// refuseFailedChecks reports the fresh check results and refuses on a
// failure the operator did not accept by name.
func refuseFailedChecks(checks []planCheck, skip []string) error {
	var names, refused []string
	for _, check := range checks {
		names = append(names, check.Name)
	}
	for _, name := range skip {
		if !slices.Contains(names, name) {
			return errors.Errorf("unknown check '%s': the checks are %s", name, strings.Join(names, ", "))
		}
		if slices.Contains(unskippableChecks, name) {
			return errors.Errorf("check %s cannot be skipped", name)
		}
	}
	for _, check := range checks {
		switch {
		case check.OK:
		case slices.Contains(skip, check.Name):
			changedMessageF("Check %s failed and is skipped: %s", check.Name, check.Detail)
		default:
			failureMessageF("Check %s failed: %s", check.Name, check.Detail)
			refused = append(refused, check.Name)
		}
	}
	if len(refused) > 0 {
		advice := ""
		if slices.ContainsFunc(refused, func(name string) bool { return !slices.Contains(unskippableChecks, name) }) {
			advice = ", or accept one with --" + pluginApplySkipCheckFlag + " <name>"
		}
		return errors.Errorf("nothing was changed: fix the failed checks (%s) and run the command again%s", strings.Join(refused, ", "), advice)
	}
	infoMessageF("Preflight: no check refuses the plan.")
	return nil
}

func (a *pluginApply) run() error {
	kubectl := fmt.Sprintf("kubectl --context %s -n %s", a.plan.KubeContext, a.plan.Namespace)
	steps := []struct {
		name string
		run  func() (skipped string, err error)
		// fix is what to do about a failure the error does not explain itself.
		fix string
	}{
		{name: "Register the package", run: a.registerPackage},
		{name: "Create the installation", run: a.createInstallation},
		{name: "Create the identities", run: a.createIdentities},
		{name: "Write the site values", run: a.writeSiteValues},
		{name: "Migrate the database", run: a.migrate,
			fix: fmt.Sprintf(" Read the migration with '%s logs job/%s' and the release with 'helm --kube-context %s -n %s status %s'.", kubectl, a.migrationJob(), a.plan.KubeContext, a.plan.Namespace, a.plan.Release)},
		{name: "Start the runtime", run: a.startRuntime,
			fix: fmt.Sprintf(" Read the rollout with '%s describe deployment/%s' and '%s logs deployment/%s'.", kubectl, a.workload(), kubectl, a.workload())},
		{name: "Activate the installation", run: a.activate},
	}
	for _, step := range steps {
		skipped, err := step.run()
		switch {
		case err != nil:
			return errors.Errorf("%s: failed: %v.%s Then run the same command again: it continues with this step", step.name, err, step.fix)
		case skipped != "":
			infoMessageF("%s: skipped (%s).", step.name, skipped)
		default:
			successMessageF("%s: done.", step.name)
		}
	}
	return nil
}

func (a *pluginApply) workload() string     { return pluginWorkloadName(a.plan.Release) }
func (a *pluginApply) migrationJob() string { return a.workload() + "-migration" }

func (a *pluginApply) registerPackage() (string, error) {
	packages, err := a.w.packages()
	if err != nil {
		return "", err
	}
	digest := a.plan.Plugin.ManifestSHA256
	// One digest is one plugin manifest, so a registered package is done
	// unless it lacks the plugin manifest the chart ships: pushing it again
	// with the plugin manifest adds it.
	registered := func(item cp.PluginPackage) bool {
		return item.ManifestSha256 == digest && (item.HasPluginManifest || a.chart.pluginManifest == nil)
	}
	if slices.ContainsFunc(packages, registered) {
		return "package " + digest + " is registered", nil
	}
	_, err = a.w.registerPackage(a.chart.registrationManifest, digest, a.chart.pluginManifest)
	return "", err
}

func (a *pluginApply) createInstallation() (string, error) {
	if a.installation != nil {
		return fmt.Sprintf("installation %s exists", a.installation.InstallationId), nil
	}
	body := cp.PluginInstallationCreate{PackageSha256: a.plan.Plugin.ManifestSHA256, BackendUrl: a.plan.BackendURL}
	if a.plan.UIOrigin != "" {
		body.UiOrigin = &a.plan.UIOrigin
	}
	item, err := a.w.create(body)
	if err != nil {
		return "", err
	}
	a.installation = &item
	return "", nil
}

func (a *pluginApply) createIdentities() (string, error) {
	item := *a.installation
	if item.ServiceUserId != nil && item.AdmissionCheckerId != nil {
		return "the identities are recorded", nil
	}
	identities := a.plan.Identities
	// The plan may predate the first plugin of this Core: reuse what Core
	// records by now rather than create a second checker.
	checkerID := cmp.Or(identities.AdmissionCheckerID, recordedAdmissionChecker(a.w.installations))
	var checker uuid.UUID
	if checkerID != "" {
		var err error
		if checker, err = uuid.Parse(checkerID); err != nil {
			return "", errors.Wrap(err, "invalid identities.admissionCheckerId in the plan")
		}
	} else if create, _ := a.cmd.Flags().GetBool(pluginApplyCreateCheckerFlag); !create {
		return "", a.firstPluginStop()
	}
	workload := pluginWorkload{issuer: identities.WorkloadIssuer, namespace: a.plan.Namespace, serviceAccount: identities.ServiceAccount, audience: identities.Audience}
	binding, err := workloadBinding(a.cmd.Context(), item, workload, "")
	if err != nil {
		return "", err
	}
	if checker == uuid.Nil {
		if checker, err = a.createAdmissionChecker(item); err != nil {
			return "", err
		}
	}
	recorded, err := a.w.setIdentity(item.InstallationId, binding.ServiceUserId, checker)
	if err != nil {
		return "", errors.Wrapf(err, "IAM holds the identities, but Core did not record them; set identities.admissionCheckerId to %s in the plan, so that the next run creates no second checker", checker)
	}
	a.installation = &recorded
	return "", nil
}

// firstPluginStop explains why apply does not create the first admission
// checker of a Core on its own: its token is shown once and the Data Plane
// has to be configured with it.
func (a *pluginApply) firstPluginStop() error {
	identities := a.plan.Identities
	return errors.Errorf("this is the first plugin of this Core: no installation records an admission checker to reuse. "+
		"Follow the first-plugin procedure: create the identities with 'octl plugin-manager create-identities %s --%s %s --%s %s --%s %s --%s %s --%s <text>', "+
		"which shows the checker's token once, and configure that token in the Data Plane. Or pass --%s --%s <file> to this command",
		a.installation.InstallationId, pluginManagerWorkloadIssuerFlag, identities.WorkloadIssuer, pluginManagerWorkloadNamespaceFlag, a.plan.Namespace,
		pluginManagerWorkloadServiceAccountFlag, identities.ServiceAccount, pluginManagerWorkloadAudienceFlag, identities.Audience, reasonFlag,
		pluginApplyCreateCheckerFlag, pluginApplyCheckerTokenFlag)
}

// createAdmissionChecker lets IAM create the checker and keeps its one-time
// token in the operator's file and nowhere else. The file is claimed before
// the checker exists: a token that cannot be stored is lost for good, and a
// file that is already there may hold the token of an earlier run.
func (a *pluginApply) createAdmissionChecker(item cp.PluginInstallation) (uuid.UUID, error) {
	path, _ := a.cmd.Flags().GetString(pluginApplyCheckerTokenFlag)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // G304: the file the operator named
	if err != nil {
		return uuid.Nil, errors.Wrapf(err, "--%s must name a new file", pluginApplyCheckerTokenFlag)
	}
	created, err := admissionChecker(a.cmd.Context(), item, "", pluginCheckerDefaultExpiryDays)
	if err != nil {
		_ = file.Close()
		_ = os.Remove(path)
		return uuid.Nil, err
	}
	if _, err = file.WriteString(created.Token); err == nil {
		err = file.Close()
	}
	if err != nil {
		return uuid.Nil, errors.Wrapf(err, "failed to store the token of admission checker %s", created.Id)
	}
	changedMessageF("The token of admission checker %s is in %s and nowhere else. Configure it in the Data Plane as the first-plugin procedure says.", created.Id, path)
	return created.Id, nil
}

// releaseValues are the plan's site values with the installation UUID:
// what the release holds after apply.
func (a *pluginApply) releaseValues() (map[string]any, error) {
	return withValue(a.plan.SiteValues, a.installation.InstallationId.String(), pluginChartRuntimeAlias, "installationId")
}

func (a *pluginApply) writeSiteValues() (string, error) {
	values, err := a.releaseValues()
	if err != nil {
		return "", err
	}
	raw, err := yaml.Marshal(values)
	if err != nil {
		return "", errors.Wrap(err, "invalid siteValues")
	}
	a.values = values
	return "", errors.Wrap(os.WriteFile(a.valuesFile, raw, 0o600), "failed to write the site values")
}

// migrate runs the first Helm phase: the migration Job, while no runtime Pod
// of this package runs.
func (a *pluginApply) migrate() (string, error) {
	migrating, err := withValue(a.values, true, pluginChartRuntimeAlias, "migration", "enabled")
	if err != nil {
		return "", err
	}
	deployed, err := a.deployedValues()
	if err != nil {
		return "", err
	}
	if sameValues(deployed, a.values) {
		// The runtime phase removed the Job: there is nothing to wait for.
		return fmt.Sprintf("release %s is past its migration", a.plan.Release), nil
	}
	job, err := a.migrationJobState()
	if err != nil {
		return "", err
	}
	// Helm can neither rerun a failed Job nor change the template of an
	// existing one: a finished Job of this release, named exactly, in the
	// plan's namespace, is deleted and the phase runs again. Any other Job is
	// left alone.
	rerun := job == nil || job.failed || !sameValues(deployed, migrating)
	if job != nil && rerun {
		switch {
		case job.release != a.plan.Release || job.namespace != a.plan.Namespace:
			return "", errors.Errorf("job/%s in namespace %s does not belong to release %s, Helm's annotations name release %q in namespace %q: apply deletes only "+
				"the migration Job of its own release; remove that Job yourself if nothing needs it", a.migrationJob(), a.plan.Namespace, a.plan.Release, job.release, job.namespace)
		case !job.complete && !job.failed:
			return "", errors.Errorf("job/%s is still running with other values than the plan's: another migration of release %s is under way; wait until it ends", a.migrationJob(), a.plan.Release)
		}
		infoMessageF("Deleting job/%s (%s) to run the migration again.", a.migrationJob(), job)
		if _, err := a.site.kubectl("-n", a.plan.Namespace, "delete", "jobs.batch", a.migrationJob(), "--cascade=foreground"); err != nil {
			return "", err
		}
	}
	if rerun {
		site, cancel := a.site.within(pluginHelmPhaseTimeout)
		defer cancel()
		if _, err := site.helm("upgrade", "--install", a.plan.Release, a.chartFile, "-n", a.plan.Namespace, "-f", a.valuesFile, "--set", "runtime.migration.enabled=true"); err != nil {
			return "", err
		}
	}
	return "", a.awaitMigration()
}

// jobState is what the conditions of a Job say, and the release and
// namespace Helm's annotations name as its owner.
type jobState struct {
	complete, failed   bool
	reason             string
	release, namespace string
}

func (j jobState) String() string {
	if j.complete {
		return "complete"
	}
	return "failed: " + j.reason
}

// migrationJobState reads the migration Job, nil while there is none.
func (a *pluginApply) migrationJobState() (*jobState, error) {
	out, err := a.site.kubectl("-n", a.plan.Namespace, "get", "jobs.batch", a.migrationJob(), "--ignore-not-found", "-o", "json")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil, err
	}
	var job struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
		Status struct {
			Conditions []struct {
				Type, Status, Reason, Message string
			} `json:"conditions"`
		} `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &job); err != nil {
		return nil, errors.Wrapf(err, "kubectl answered no JSON for job/%s", a.migrationJob())
	}
	state := &jobState{release: job.Metadata.Annotations["meta.helm.sh/release-name"], namespace: job.Metadata.Annotations["meta.helm.sh/release-namespace"]}
	for _, condition := range job.Status.Conditions {
		if condition.Status != "True" {
			continue
		}
		switch condition.Type {
		case "Complete":
			state.complete = true
		case "Failed":
			state.failed, state.reason = true, condition.Reason+": "+condition.Message
		}
	}
	return state, nil
}

// awaitMigration waits until the migration Job completes or fails.
func (a *pluginApply) awaitMigration() error {
	infoMessageF("Waiting up to %s for job/%s.", pluginMigrationTimeout, a.migrationJob())
	deadline := time.Now().Add(pluginMigrationTimeout)
	for {
		job, err := a.migrationJobState()
		switch {
		case err != nil:
			return err
		case job != nil && job.complete:
			return nil
		case job != nil && job.failed:
			return errors.Errorf("job/%s failed (%s); the next run deletes it and migrates again", a.migrationJob(), job.reason)
		case time.Now().After(deadline):
			return errors.Errorf("job/%s did not finish within %s", a.migrationJob(), pluginMigrationTimeout)
		}
		select {
		case <-a.cmd.Context().Done():
			return a.cmd.Context().Err()
		case <-time.After(pluginMigrationPoll):
		}
	}
}

// startRuntime runs the second Helm phase. The rollout is waited for even
// when the release already is in this phase: a run may have stopped there.
func (a *pluginApply) startRuntime() (string, error) {
	deployed, err := a.deployedValues()
	if err != nil {
		return "", err
	}
	skipped := ""
	if sameValues(deployed, a.values) {
		skipped = fmt.Sprintf("release %s runs %s %s with these values", a.plan.Release, a.plan.Chart.Name, a.plan.Chart.Version)
	} else {
		site, cancel := a.site.within(pluginHelmPhaseTimeout)
		defer cancel()
		if _, err := site.helm("upgrade", a.plan.Release, a.chartFile, "-n", a.plan.Namespace, "-f", a.valuesFile); err != nil {
			return "", err
		}
	}
	infoMessageF("Waiting up to %s for deployment/%s.", pluginRolloutTimeout, a.workload())
	site, cancel := a.site.within(pluginRolloutTimeout + time.Minute)
	defer cancel()
	_, err = site.kubectl("-n", a.plan.Namespace, "rollout", "status", "deployment/"+a.workload(), "--timeout="+pluginRolloutTimeout.String())
	return skipped, err
}

// deployedValues returns the values the plan's Helm release was last
// upgraded with, when it is deployed with the plan's chart. Anything else is
// nil: the phase has to run.
func (a *pluginApply) deployedValues() (map[string]any, error) {
	release, err := a.site.release(a.plan.Namespace, a.plan.Release)
	if err != nil {
		return nil, err
	}
	if release == nil || release.Status != "deployed" || release.Chart != a.plan.Chart.Name+"-"+a.plan.Chart.Version {
		return nil, nil
	}
	out, err := a.site.helm("get", "values", a.plan.Release, "-n", a.plan.Namespace, "-o", "json")
	if err != nil {
		return nil, err
	}
	var values map[string]any
	return values, errors.Wrap(json.Unmarshal([]byte(out), &values), "helm get values answered no JSON")
}

func (a *pluginApply) activate() (string, error) {
	// The Helm phases take minutes: decide on what Core records now.
	w, err := newPluginManagerWriter(a.cmd)
	if err != nil {
		return "", err
	}
	item, err := w.installation(a.installation.InstallationId)
	if err != nil {
		return "", err
	}
	if item.State == cp.PluginInstallationStateActive {
		return "the installation is active", nil
	}
	_, err = w.transition(item.InstallationId, cp.PluginInstallationActionActivate)
	return "", err
}

// withValue returns a copy of values with the key at path set.
func withValue(values map[string]any, value any, path ...string) (map[string]any, error) {
	raw, err := json.Marshal(values)
	if err != nil {
		return nil, errors.Wrap(err, "invalid siteValues")
	}
	result := map[string]any{}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, errors.Wrap(err, "invalid siteValues")
	}
	at := result
	for i, key := range path[:len(path)-1] {
		next, ok := at[key].(map[string]any)
		if _, exists := at[key]; exists && !ok {
			return nil, errors.Errorf("siteValues.%s is not a mapping", strings.Join(path[:i+1], "."))
		} else if !exists {
			next = map[string]any{}
			at[key] = next
		}
		at = next
	}
	at[path[len(path)-1]] = value
	return result, nil
}

// sameValues compares Helm values by their JSON form, which is how Helm
// reports them.
func sameValues(a, b map[string]any) bool {
	left, errLeft := json.Marshal(a)
	right, errRight := json.Marshal(b)
	return errLeft == nil && errRight == nil && a != nil && b != nil && bytes.Equal(left, right)
}

func init() {
	flags := ApplyPluginInstallation.Flags()
	flags.String(reasonFlag, "", "Why the change is made, recorded in the audit trail")
	_ = ApplyPluginInstallation.MarkFlagRequired(reasonFlag)
	flags.StringSlice(pluginApplySkipCheckFlag, nil, "Accept this failed preflight check by name (repeatable)")
	flags.String(pluginApplyValuesOutFlag, "", "Write the site values with the installation UUID to this file (default: <release>-site.yaml next to the plan)")
	flags.Bool(pluginApplyCreateCheckerFlag, false, "First plugin of a Core: create the admission checker instead of stopping before the identities")
	flags.String(pluginApplyCheckerTokenFlag, "", "New file (mode 0600) that receives the created admission checker's one-time token; it is never printed")
	ApplyPluginInstallation.MarkFlagsRequiredTogether(pluginApplyCreateCheckerFlag, pluginApplyCheckerTokenFlag)
	PluginManagerCmd.AddCommand(ApplyPluginInstallation)
}
