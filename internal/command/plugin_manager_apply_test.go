package command

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
)

const (
	pmApplyReason   = "install the sample plugin"
	pmPostPackages  = "POST /plugin-packages"
	pmPostInstalls  = "POST /plugin-installations"
	pmStepDone      = "done"
	pmStepSkipped   = "skipped"
	pmCreateChecker = "--" + pluginApplyCreateCheckerFlag
	pmCheckerToken  = "--" + pluginApplyCheckerTokenFlag

	helmInContext     = "helm --kube-context " + stubContext + " "
	helmListRelease   = helmInContext + "list --deployed --failed --pending --superseded --uninstalled --uninstalling -n stellwerk-plugins --filter ^sample-plugin$ -o json"
	helmGetValues     = helmInContext + "get values sample-plugin -n stellwerk-plugins -o json"
	kubectlGetJob     = kubectlInContext + "-n stellwerk-plugins get jobs.batch sample-plugin-runtime-migration --ignore-not-found -o json"
	kubectlDeleteJob  = kubectlInContext + "-n stellwerk-plugins delete jobs.batch sample-plugin-runtime-migration --cascade=foreground"
	stubMigrationJob  = stubNamespace + "/jobs.batch/sample-plugin-runtime-migration"
	kubectlRollout    = kubectlInContext + "-n stellwerk-plugins rollout status deployment/sample-plugin-runtime --timeout=10m0s"
	kubectlClusterUID = kubectlInContext + "get namespaces kube-system -o json"
	sampleSiteValues  = "sample-plugin-site.yaml"
)

var pmStepLine = regexp.MustCompile(`(?m)^[A-Z][a-z ]+: (done|skipped)\b`)

// plannedSample is a reviewed plan for the sample plugin on the stub
// cluster, as apply tests start from it.
type plannedSample struct {
	t       *testing.T
	ctx     context.Context
	fixture *pluginManagerServer
	cluster *stubCluster
	chart   string
	plan    string
	values  string
}

// planSample plans the sample chart's installation. Unless it is the first
// plugin, Core already has an installation whose admission checker it reuses.
func planSample(t *testing.T, firstPlugin bool) *plannedSample {
	t.Helper()
	return planSampleChart(t, firstPlugin, nil)
}

// planSampleChart plans the installation of the sample chart with replaced
// files (see sampleChartWith).
func planSampleChart(t *testing.T, firstPlugin bool, replace map[string]string) *plannedSample {
	t.Helper()
	fixture, ctx := newPluginManagerServer(t)
	if !firstPlugin {
		pmOtherInstallation(fixture)
	}
	s := &plannedSample{t: t, ctx: ctx, fixture: fixture, cluster: newStubCluster(t), chart: archiveSampleChart(t, replace)}
	dir := t.TempDir()
	s.plan, s.values = filepath.Join(dir, "plan.yaml"), filepath.Join(dir, sampleSiteValues)
	_, _, err := pmPlan(t, ctx, s.chart, "--"+pluginPlanOutFlag, s.plan)
	require.NoError(t, err)
	// From here on the shell's current context is another cluster.
	s.cluster.write("current-context", stubLaptopContext+"\n")
	s.cluster.calls()
	fixture.clearRequests()
	return s
}

func (s *plannedSample) apply(extra ...string) (string, string, error) {
	return pmRun(s.ctx, append([]string{pmTestCmd, pmApplyCmd, s.plan, reasonArg, pmApplyReason}, extra...)...)
}

// installation is the sample plugin's installation in Core.
func (s *plannedSample) installation() *cp.PluginInstallation {
	s.t.Helper()
	for _, item := range s.fixture.installations {
		if item.PluginId == samplePlugin {
			return item
		}
	}
	require.Fail(s.t, "Core has no installation of the sample plugin")
	return nil
}

// editPlan changes the plan file the way a reviewer would.
func (s *plannedSample) editPlan(edit func(plan map[string]any)) {
	s.t.Helper()
	var plan map[string]any
	require.NoError(s.t, yaml.Unmarshal([]byte(readTestFile(s.t, s.plan)), &plan))
	edit(plan)
	raw, err := yaml.Marshal(plan)
	require.NoError(s.t, err)
	require.NoError(s.t, os.WriteFile(s.plan, raw, 0o600))
}

func planValueAt(plan map[string]any, path ...string) map[string]any {
	for _, key := range path {
		plan = plan[key].(map[string]any)
	}
	return plan
}

func (s *plannedSample) siteValues() map[string]any {
	s.t.Helper()
	var values map[string]any
	require.NoError(s.t, yaml.Unmarshal([]byte(readTestFile(s.t, s.values)), &values))
	return values
}

// helmDeployed makes the helm stub answer as Helm does once the release was
// upgraded with the written site values, in the migration phase or after it.
func (s *plannedSample) helmDeployed(chartVersion string, migrating bool) {
	s.t.Helper()
	values := s.siteValues()
	if migrating {
		values["runtime"].(map[string]any)["migration"] = map[string]any{"enabled": true}
	}
	raw, err := json.Marshal(values)
	require.NoError(s.t, err)
	s.cluster.put("helm-values", string(raw))
	s.cluster.put("helm-list", `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"deployed","chart":"sample-plugin-`+chartVersion+`"}]`)
}

// stepCalls are the calls of the Helm phases: every call after the
// preflight, which ends with the release check's 'helm list'.
func (s *plannedSample) stepCalls() []string {
	calls := s.cluster.calls()
	return calls[slices.Index(calls, helmListRelease)+1:]
}

func (s *plannedSample) helmMigrate() string {
	return helmInContext + "upgrade --install sample-plugin " + stubVerifiedChart + " -n stellwerk-plugins -f " + s.values + " --set runtime.migration.enabled=true"
}

func (s *plannedSample) helmRun() string {
	return helmInContext + "upgrade sample-plugin " + stubVerifiedChart + " -n stellwerk-plugins -f " + s.values
}

// stepOutcomes are the outcomes of the seven steps a run printed, in order.
func stepOutcomes(stderr string) []string {
	var outcomes []string
	for _, line := range pmStepLine.FindAllStringSubmatch(stderr, -1) {
		outcomes = append(outcomes, line[1])
	}
	return outcomes
}

func TestApplyInstallsThePlanStepByStep(t *testing.T) {
	s := planSample(t, false)

	stdout, stderr, err := s.apply()
	require.NoError(t, err)
	item := s.installation()
	id := item.InstallationId.String()

	require.Equal(t, []string{
		kubectlClusterUID,
		kubectlInContext + "get namespaces stellwerk-plugins -o name",
		kubectlInContext + "-n stellwerk-plugins get secrets sample-plugin-images -o name",
		kubectlInContext + "-n stellwerk-plugins get secrets plugin-gateway-public-key-v1 -o name",
		kubectlInContext + "-n stellwerk-plugins get secrets core-api-ca-v1 -o name",
		kubectlInContext + "get customresourcedefinitions.apiextensions.k8s.io certificates.cert-manager.io -o name",
		kubectlInContext + "get customresourcedefinitions.apiextensions.k8s.io clusters.postgresql.cnpg.io -o name",
		kubectlInContext + "get clusterissuers.cert-manager.io plugin-ca -o name",
		kubectlInContext + "get clusterissuers.cert-manager.io console-issuer -o name",
		kubectlInContext + "get gatewayclasses.gateway.networking.k8s.io envoy -o name",
		helmListRelease,
		helmListRelease,
		kubectlGetJob,
		s.helmMigrate(),
		kubectlGetJob,
		helmListRelease,
		s.helmRun(),
		kubectlRollout,
	}, s.cluster.calls(), "every call names the plan's context; the shell's current context is never asked for")
	require.Equal(t, []string{
		pmTestGetInstallations,
		pmTestGetPackages,
		pmPostPackages,
		pmPostInstalls,
		"PUT /plugin-installations/" + id + "/identity",
		pmTestGetInstallations,
		"POST /plugin-installations/" + id + "/actions/activate",
	}, s.fixture.requestLines())
	require.Equal(t, []string{"GET " + pmIamBindings, "POST " + pmIamBindings}, s.fixture.iam.requestLines(), "the recorded admission checker is reused")
	require.Equal(t, map[string]any{
		"issuer": pmTestIssuer, "namespace": stubNamespace, "service_account": "sample-plugin-runtime", "audience": sampleAudience,
		"plugin_id": samplePlugin, "installation_id": id, "platform_principal": map[string]any{"display_name": samplePlugin},
	}, s.fixture.iam.bodies[1])
	for _, write := range s.fixture.writes() {
		require.Equal(t, pmApplyReason, write.body["reason"])
	}
	require.JSONEq(t, sampleChartFiles[pluginChartRegistrationManifestFile], string(s.fixture.packages[0].Manifest))
	require.NotContains(t, s.fixture.writes()[0].body, "plugin_manifest", "a chart without a plugin manifest registers the package as before")
	require.Equal(t, readTestFile(t, s.chart), readTestFile(t, filepath.Join(s.cluster.dir, "deployed-chart")), "Helm deploys the verified archive")
	require.NoFileExists(t, strings.TrimSpace(readTestFile(t, filepath.Join(s.cluster.dir, "deployed-chart-path"))), "apply removes its copy")

	require.Equal(t, cp.PluginInstallationStateActive, item.State)
	require.Equal(t, sampleBackend, item.BackendUrl)
	require.Equal(t, "https://"+stubUIHost, *item.UiOrigin)
	require.Equal(t, pmTestAdmissionChecker, item.AdmissionCheckerId.String())
	require.Equal(t, s.fixture.iam.bindings[0].ServiceUserId, *item.ServiceUserId)

	for _, step := range []string{"Register the package", "Create the installation", "Create the identities", "Write the site values", "Migrate the database", "Start the runtime", "Activate the installation"} {
		require.Contains(t, stderr, step+": done.\n")
	}
	require.Contains(t, stderr, "Installation "+id+" of "+samplePlugin+" is active. Site values for later Helm upgrades: "+s.values+".\n")
	require.JSONEq(t, `{"plugin_id":"`+samplePlugin+`","installation_uuid":"`+id+`","note":"A licence for single organisations also needs the UUID of each organisation."}`, stdout)

	info, err := os.Stat(s.values)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	require.Equal(t, id, s.siteValues()["runtime"].(map[string]any)["installationId"])
}

// The stub helm accepts any flag. The installed helm does not: Helm 4 dropped
// 'list --all', and apply stopped at its release check on every cluster.
func TestApplyCallsHelmOnlyWithFlagsTheInstalledHelmKnows(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is not installed")
	}
	s := planSample(t, false)
	_, _, err = s.apply()
	require.NoError(t, err)

	checked := 0
	for _, call := range s.cluster.calls() {
		args, isHelm := strings.CutPrefix(call, "helm ")
		if !isHelm {
			continue
		}
		// With --help helm parses the flags and exits without acting.
		out, err := exec.CommandContext(t.Context(), helm, append(strings.Fields(args), "--help")...).CombinedOutput() //nolint:gosec // G204: the installed helm, with the arguments apply just used
		require.NoError(t, err, "helm %s: %s", args, out)
		checked++
	}
	require.Positive(t, checked)
}

func TestApplyKeepsHelmOnTheClusterOfThePlan(t *testing.T) {
	s := planSample(t, false)
	// Helm would let these override the plan's kube context.
	t.Setenv("HELM_KUBEAPISERVER", "https://api.elsewhere.example.test")
	t.Setenv("HELM_KUBETOKEN", "token-of-another-cluster")

	_, _, err := s.apply()
	require.NoError(t, err)
	require.Contains(t, s.stepCalls(), s.helmRun())
}

func TestApplyPassesEditedSiteValuesThrough(t *testing.T) {
	s := planSample(t, false)
	hostAliases := []any{map[string]any{"ip": "10.0.0.7", "hostnames": []any{"api.example.test"}}}
	var reviewed map[string]any
	s.editPlan(func(plan map[string]any) {
		reviewed = plan["siteValues"].(map[string]any)
		reviewed["database"] = map[string]any{"mode": "external"}
		runtime := reviewed["runtime"].(map[string]any)
		runtime["hostAliases"] = hostAliases
		runtime["networkPolicy"] = map[string]any{"dns": map[string]any{"podSelector": map[string]any{"k8s-app": "coredns"}}}
		runtime["replicaCount"] = 2
	})
	values := filepath.Join(t.TempDir(), "site.yaml")

	_, _, err := s.apply("--"+pluginApplyValuesOutFlag, values)
	require.NoError(t, err)
	s.values = values
	reviewed["runtime"].(map[string]any)["installationId"] = s.installation().InstallationId.String()
	reviewed["runtime"].(map[string]any)["replicaCount"] = float64(2)
	require.Equal(t, reviewed, s.siteValues(), "Helm gets the reviewed values and the installation UUID, nothing else")
	require.Contains(t, s.stepCalls(), s.helmRun())
}

func TestApplyRefusesAPlanForAnotherCoreOrCluster(t *testing.T) {
	s := planSample(t, false)

	s.editPlan(func(plan map[string]any) { plan["coreApiUrl"] = "https://api.other.test" })
	_, _, err := s.apply()
	require.EqualError(t, err, "the plan was written for the Core at https://api.other.test, but octl is configured for "+os.Getenv("PO_API_URL"))
	require.Empty(t, s.cluster.calls())

	s.editPlan(func(plan map[string]any) {
		plan["coreApiUrl"], plan["kubeContext"] = os.Getenv("PO_API_URL"), "decommissioned"
	})
	_, _, err = s.apply()
	require.ErrorContains(t, err, "cannot read the identity of the cluster of kube context decommissioned: kubectl --context decommissioned get namespaces kube-system -o json: ")

	// Another kubeconfig names another cluster "reference" too.
	s.editPlan(func(plan map[string]any) { plan["kubeContext"] = stubContext })
	s.cluster.put(stubKubeSystem, `{"metadata":{"uid":"9c0ffee0-0000-4000-8000-000000000000"}}`)
	s.cluster.calls()
	_, _, err = s.apply()
	require.EqualError(t, err, "the plan was written for the cluster whose kube-system namespace has UID "+stubClusterUID+
		", but kube context reference reaches the cluster with UID 9c0ffee0-0000-4000-8000-000000000000: apply it with the kubeconfig the plan was written with, or plan again")
	require.Equal(t, []string{kubectlClusterUID}, s.cluster.calls(), "nothing else is read")
	s.cluster.put(stubKubeSystem, stubSite[stubKubeSystem])

	s.editPlan(func(plan map[string]any) { plan["schemaVersion"] = 2 })
	_, _, err = s.apply()
	require.EqualError(t, err, "the plan has schema version 2, this octl applies version 1; plan again")
	require.Empty(t, s.fixture.requestLines(), "Core was not asked")
	require.NoFileExists(t, s.values)
}

func TestApplyRefusesAPlanItCannotCarryOutAsWritten(t *testing.T) {
	s := planSample(t, false)
	original := readTestFile(t, s.plan)
	for name, test := range map[string]struct {
		appended string
		edit     func(plan map[string]any)
		want     string
	}{
		"a duplicate key": {appended: "namespace: kube-system\n", want: `key "namespace" already set in map`},
		"an unknown key":  {appended: "namespaec: kube-system\n", want: `unknown field "namespaec"`},
		"a release outside the plan's directory": {edit: func(plan map[string]any) { plan["release"] = "../../sample" },
			want: `release "../../sample" is not a DNS label of at most 45 characters that starts with a letter, which <release>-runtime-migration needs (--release)`},
		"a release too long for the migration Job": {edit: func(plan map[string]any) { plan["release"] = strings.Repeat("s", 46) }, want: "is not a DNS label of at most 45 characters"},
		"a namespace that is no DNS label":         {edit: func(plan map[string]any) { plan["namespace"] = "Plugins" }, want: `namespace "Plugins" is not a DNS label`},
		"a chart reference that is not pinned": {edit: func(plan map[string]any) {
			planValueAt(plan, "chart")["reference"] = "oci://registry.example.test/charts/sample-plugin:1.2.3"
		},
			want: "chart reference oci://registry.example.test/charts/sample-plugin:1.2.3 is not pinned by digest"},
		"a relative chart path": {edit: func(plan map[string]any) { planValueAt(plan, "chart")["reference"] = "sample-plugin-1.2.3-rc.1.tgz" },
			want: "chart reference sample-plugin-1.2.3-rc.1.tgz is not the absolute path of a chart archive"},
		"an admission checker that is no UUID": {edit: func(plan map[string]any) { planValueAt(plan, "identities")["admissionCheckerId"] = "checker" },
			want: `identities.admissionCheckerId "checker" is not a UUID`},
		"a Secret name that is no DNS name": {edit: func(plan map[string]any) {
			planValueAt(plan, "siteValues", "runtime", "images")["pullSecrets"] = []any{map[string]any{"name": "registry credentials"}}
		}, want: `siteValues name the Secret or issuer "registry credentials", which is not a DNS name`},
		"an edited namespace": {edit: func(plan map[string]any) { plan["namespace"] = "other-plugins" },
			want: "backendUrl or identities.serviceAccount does not derive from release and namespace: plan again instead of editing release or namespace"},
		"an edited ServiceAccount": {edit: func(plan map[string]any) { planValueAt(plan, "identities")["serviceAccount"] = "default" },
			want: "backendUrl or identities.serviceAccount does not derive from release and namespace"},
		"an edited licence trust": {edit: func(plan map[string]any) { planValueAt(plan, "licenceTrust")["source"] = "package" },
			want: "chart, plugin, licenceTrust or identities.audience is not what the chart says"},
		"an edited plugin": {edit: func(plan map[string]any) { planValueAt(plan, "plugin")["hasPluginManifest"] = true },
			want: "chart, plugin, licenceTrust or identities.audience is not what the chart says"},
		"site values that switch the migration": {edit: func(plan map[string]any) {
			planValueAt(plan, "siteValues", "runtime")["migration"] = map[string]any{"enabled": true}
		},
			want: "siteValues set runtime.migration.enabled, which apply owns"},
		"site values that rename the workload": {edit: func(plan map[string]any) { planValueAt(plan, "siteValues", "runtime")["nameOverride"] = "rollouts" },
			want: "siteValues set runtime.nameOverride, which apply owns"},
	} {
		require.NoError(t, os.WriteFile(s.plan, []byte(original+test.appended), 0o600))
		if test.edit != nil {
			s.editPlan(test.edit)
		}
		_, _, err := s.apply()
		require.ErrorContains(t, err, test.want, name)
	}
	require.Empty(t, s.fixture.requestLines(), "Core was never asked")
	require.NoFileExists(t, s.values)

	_, _, err := pmPlan(t, s.ctx, s.chart, "--"+pluginPlanKubeContextFlag, stubContext, "--"+pluginPlanReleaseFlag, "Sample-Plugin")
	require.ErrorContains(t, err, `the plan is invalid: release "Sample-Plugin" is not a DNS label`, "plan validates before it writes")
}

func TestApplyRunsTheChecksAgainAndRefusesWhileOneFails(t *testing.T) {
	s := planSample(t, false)
	s.cluster.remove(stubSecrets + pluginCoreAPICASecret)
	s.cluster.remove("_/customresourcedefinitions.apiextensions.k8s.io/clusters.postgresql.cnpg.io")

	_, stderr, err := s.apply()
	require.EqualError(t, err, "nothing was changed: fix the failed checks (core-api-ca, cloudnative-pg-crd) and run the command again, or accept one with --skip-check <name>")
	require.Contains(t, stderr, "Check core-api-ca failed: "+kubectlInContext+`-n stellwerk-plugins get secrets core-api-ca-v1 -o name: Error from server (NotFound): secrets "core-api-ca-v1" not found`+"\n")
	require.Empty(t, s.fixture.writes())
	require.Empty(t, s.stepCalls(), "only the kubeconfig was read besides the checks")

	_, _, err = s.apply("--"+pluginApplySkipCheckFlag, "cloudnative-pg")
	require.ErrorContains(t, err, "unknown check 'cloudnative-pg': the checks are namespace, pull-secret, gateway-public-key, core-api-ca, cert-manager-crd, cloudnative-pg-crd, plugin-ca-issuer, ui-issuer, gateway-class, release, installation")
	for _, check := range []string{checkRelease, checkInstallation} {
		_, _, err = s.apply("--"+pluginApplySkipCheckFlag, check)
		require.EqualError(t, err, "check "+check+" cannot be skipped")
	}

	// The plan still records both checks as passed: the fresh results decide,
	// so a fixed problem needs no new plan and a skipped one is named.
	s.cluster.put(stubSecrets+pluginCoreAPICASecret, "")
	_, stderr, err = s.apply("--"+pluginApplySkipCheckFlag, checkCloudNativePG)
	require.NoError(t, err)
	require.Contains(t, stderr, "Check cloudnative-pg-crd failed and is skipped: ")
	require.Equal(t, cp.PluginInstallationStateActive, s.installation().State)
}

func TestApplyRefusesToTakeOverTheReleaseOfAnotherChart(t *testing.T) {
	s := planSample(t, false)
	for _, foreign := range []string{"someone-elses-app-4.0.0", "sample-plugin-extras-1.0.0"} {
		s.cluster.put("helm-list", `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"deployed","chart":"`+foreign+`"}]`)

		_, stderr, err := s.apply()
		require.ErrorContains(t, err, "fix the failed checks (release)")
		require.Contains(t, stderr, "Check release failed: release sample-plugin in namespace stellwerk-plugins runs chart "+foreign+", not sample-plugin: plan again with another --release\n")
		require.Empty(t, s.fixture.writes())
		require.Empty(t, s.stepCalls(), "Helm does not touch the release")
	}

	// A release of the plan's chart, in whatever version or state, is the plugin's own.
	s.cluster.put("helm-list", `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"failed","chart":"sample-plugin-1.2.2"}]`)
	_, _, err := s.apply()
	require.NoError(t, err)
}

func TestApplyRefusesAChartThatChangedSinceThePlan(t *testing.T) {
	s := planSample(t, false)
	planned := fileSHA256(t, s.chart)
	// A template changed: nothing the contract reads, everything Helm deploys.
	require.NoError(t, os.Rename(archiveSampleChart(t, map[string]string{"templates/job.yaml": "kind: Job\n"}), s.chart))

	_, _, err := s.apply()
	require.EqualError(t, err, s.chart+" is not the chart archive the plan was written for: its SHA-256 is "+fileSHA256(t, s.chart)+", not "+planned+"; plan again")
	require.Empty(t, s.fixture.requestLines(), "Core was not asked")
	require.Equal(t, []string{kubectlClusterUID}, s.cluster.calls(), "only the cluster's identity was read")
}

func TestApplyRegistersThePluginManifestThePlanNames(t *testing.T) {
	s := planSampleChart(t, false, withPluginManifest(samplePluginManifest))

	_, _, err := s.apply()
	require.NoError(t, err)
	push := s.fixture.writes()[0]
	require.Equal(t, pmPostPackages, push.String())
	encoded, _ := push.body["plugin_manifest"].(string)
	sent, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	//nolint:testifylint // encoded-compare: the bytes are the point, JSONEq would accept a re-encoding
	require.Equal(t, samplePluginManifest, string(sent), "the chart's file byte for byte")
	require.Equal(t, fmt.Sprintf("%x", sha256.Sum256(sent)), push.body["manifest_sha256"])
	require.True(t, s.fixture.packages[0].HasPluginManifest)
	require.Equal(t, cp.PluginInstallationStateActive, s.installation().State)
}

func TestApplyAddsThePluginManifestToAPackageRegisteredWithoutIt(t *testing.T) {
	s := planSampleChart(t, false, withPluginManifest(samplePluginManifest))
	registration := writeTestFile(t, "registration-manifest.json", sampleChartFiles[pluginChartRegistrationManifestFile])
	_, _, err := pmRun(s.ctx, pmTestCmd, "register-package", registration, "--"+pluginManagerManifestSHA256Flag, fmt.Sprintf("%x", sha256.Sum256([]byte(samplePluginManifest))),
		reasonArg, "registered by an octl without --plugin-manifest")
	require.NoError(t, err)
	require.False(t, s.fixture.packages[0].HasPluginManifest)

	_, stderr, err := s.apply()
	require.NoError(t, err)
	require.Contains(t, stderr, "Register the package: done.\n")
	require.Len(t, s.fixture.packages, 1)
	require.True(t, s.fixture.packages[0].HasPluginManifest)

	s.helmDeployed(sampleChartVersion, false)
	s.fixture.clearRequests()
	_, stderr, err = s.apply()
	require.NoError(t, err)
	require.Contains(t, stderr, "Register the package: skipped (package "+s.fixture.packages[0].ManifestSha256+" is registered).\n")
	require.NotContains(t, s.fixture.requestLines(), pmPostPackages)
}

func TestApplyContinuesWhereItStopped(t *testing.T) {
	done, skipped := pmStepDone, pmStepSkipped
	for name, test := range map[string]struct {
		// stop makes the step fail; resume removes the cause and leaves Helm as the run before would have.
		stop, resume func(s *plannedSample)
		failed       string
		// outcomes and calls are those of the second run.
		outcomes []string
		calls    func(s *plannedSample) []string
	}{
		"registering the package": {
			stop: func(s *plannedSample) {
				s.fixture.refuse = map[string]string{pmPostPackages: "plugin_manager_forbidden"}
			},
			resume:   func(s *plannedSample) { s.fixture.refuse = nil },
			failed:   "Register the package: failed: failed to register package " + samplePackage + " (plugin_manager_forbidden)",
			outcomes: []string{done, done, done, done, done, done, done},
		},
		"creating the installation": {
			stop: func(s *plannedSample) {
				s.fixture.refuse = map[string]string{pmPostInstalls: "plugin_manager_forbidden"}
			},
			resume:   func(s *plannedSample) { s.fixture.refuse = nil },
			failed:   "Create the installation: failed: failed to install package " + samplePackage + " (plugin_manager_forbidden)",
			outcomes: []string{skipped, done, done, done, done, done, done},
		},
		"recording the identities": {
			stop:   func(s *plannedSample) { s.fixture.identityRefusal = pluginWorkloadBindingMissing },
			resume: func(s *plannedSample) { s.fixture.identityRefusal = "" },
			failed: "Create the identities: failed: IAM holds the identities, but Core did not record them; set identities.admissionCheckerId to " + pmTestAdmissionChecker +
				" in the plan, so that the next run creates no second checker: failed to set the identity of installation ",
			outcomes: []string{skipped, skipped, done, done, done, done, done},
		},
		"the migration upgrade": {
			stop:     func(s *plannedSample) { s.cluster.failing("upgrade --install") },
			resume:   func(s *plannedSample) { s.cluster.failing("") },
			failed:   "Migrate the database: failed: " + helmInContext + "upgrade --install sample-plugin ",
			outcomes: []string{skipped, skipped, skipped, done, done, done, done},
			calls: func(s *plannedSample) []string {
				return []string{helmListRelease, kubectlGetJob, s.helmMigrate(), kubectlGetJob, helmListRelease, s.helmRun(), kubectlRollout}
			},
		},
		"a failed migration Job": {
			stop: func(s *plannedSample) {
				s.cluster.put("migration-job-status", `{"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded","message":"Job has reached the specified backoff limit"}]}`)
			},
			resume: func(s *plannedSample) {
				s.cluster.remove("migration-job-status")
				s.helmDeployed(sampleChartVersion, true)
			},
			failed: "Migrate the database: failed: job/sample-plugin-runtime-migration failed (BackoffLimitExceeded: Job has reached the specified backoff limit); the next run deletes it and migrates again. " +
				"Read the migration with 'kubectl --context reference -n stellwerk-plugins logs job/sample-plugin-runtime-migration'",
			outcomes: []string{skipped, skipped, skipped, done, done, done, done},
			calls: func(s *plannedSample) []string {
				return []string{helmListRelease, helmGetValues, kubectlGetJob, kubectlDeleteJob, s.helmMigrate(), kubectlGetJob, helmListRelease, helmGetValues, s.helmRun(), kubectlRollout}
			},
		},
		"the runtime upgrade": {
			stop:     func(s *plannedSample) { s.cluster.failing("upgrade sample-plugin") },
			resume:   func(s *plannedSample) { s.cluster.failing(""); s.helmDeployed(sampleChartVersion, true) },
			failed:   "Start the runtime: failed: " + helmInContext + "upgrade sample-plugin ",
			outcomes: []string{skipped, skipped, skipped, done, done, done, done},
			calls: func(s *plannedSample) []string {
				return []string{helmListRelease, helmGetValues, kubectlGetJob, kubectlGetJob, helmListRelease, helmGetValues, s.helmRun(), kubectlRollout}
			},
		},
		"the rollout": {
			stop:     func(s *plannedSample) { s.cluster.failing("rollout status") },
			resume:   func(s *plannedSample) { s.cluster.failing(""); s.helmDeployed(sampleChartVersion, false) },
			failed:   "Start the runtime: failed: " + kubectlRollout + ": error: the stub was told to fail. Read the rollout with 'kubectl --context reference -n stellwerk-plugins describe deployment/sample-plugin-runtime'",
			outcomes: []string{skipped, skipped, skipped, done, skipped, skipped, done},
			calls: func(s *plannedSample) []string {
				return []string{helmListRelease, helmGetValues, helmListRelease, helmGetValues, kubectlRollout}
			},
		},
		"the activation": {
			stop:     func(s *plannedSample) { s.fixture.activationRefusal = pmTestUnreachable },
			resume:   func(s *plannedSample) { s.fixture.activationRefusal = ""; s.helmDeployed(sampleChartVersion, false) },
			failed:   "Activate the installation: failed: failed to activate installation ",
			outcomes: []string{skipped, skipped, skipped, done, skipped, skipped, done},
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := planSample(t, false)
			test.stop(s)
			_, _, err := s.apply()
			require.ErrorContains(t, err, test.failed)
			require.ErrorContains(t, err, " Then run the same command again: it continues with this step")

			test.resume(s)
			s.cluster.calls()
			_, stderr, err := s.apply()
			require.NoError(t, err)
			require.Equal(t, test.outcomes, stepOutcomes(stderr))
			if test.calls != nil {
				require.Equal(t, test.calls(s), s.stepCalls())
			}
			require.Equal(t, cp.PluginInstallationStateActive, s.installation().State)
			require.Len(t, s.fixture.packages, 1)
			require.Len(t, s.fixture.iam.bindings, 1)
		})
	}
}

func TestApplyOfAFinishedInstallationChangesNothing(t *testing.T) {
	s := planSample(t, false)
	_, _, err := s.apply()
	require.NoError(t, err)
	s.helmDeployed(sampleChartVersion, false)
	s.cluster.calls()
	s.fixture.clearRequests()
	s.fixture.iam.clearRequests()

	_, stderr, err := s.apply()
	require.NoError(t, err)
	require.Equal(t, []string{pmStepSkipped, pmStepSkipped, pmStepSkipped, pmStepDone, pmStepSkipped, pmStepSkipped, pmStepSkipped}, stepOutcomes(stderr))
	require.Contains(t, stderr, "Register the package: skipped (package "+samplePackage+" is registered).\n")
	require.Contains(t, stderr, "Create the installation: skipped (installation "+s.installation().InstallationId.String()+" exists).\n")
	require.Contains(t, stderr, "Create the identities: skipped (the identities are recorded).\n")
	require.Contains(t, stderr, "Migrate the database: skipped (release sample-plugin is past its migration).\n")
	require.Contains(t, stderr, "Start the runtime: skipped (release sample-plugin runs sample-plugin 1.2.3-rc.1 with these values).\n")
	require.Contains(t, stderr, "Activate the installation: skipped (the installation is active).\n")
	require.Empty(t, s.fixture.writes())
	require.Empty(t, s.fixture.iam.requestLines())
	require.Equal(t, []string{helmListRelease, helmGetValues, helmListRelease, helmGetValues, helmListRelease, helmGetValues, kubectlRollout}, s.stepCalls(),
		"the release is compared with the plan, and the rollout is still verified")
}

func TestApplyLeavesARunningPluginAlone(t *testing.T) {
	s := planSample(t, false)
	_, _, err := s.apply()
	require.NoError(t, err)
	id := s.installation().InstallationId.String()
	refusal := "installation " + id + " of " + samplePlugin + " is active, but release sample-plugin does not run sample-plugin 1.2.3-rc.1 with the plan's values: " +
		"changing the chart or the values of a running plugin is an upgrade or a configuration change, which is done with Helm as the operations guide describes, not with apply"

	for _, test := range []struct {
		name   string
		deploy func()
	}{
		{name: "another chart version", deploy: func() { s.helmDeployed("1.2.2", false) }},
		{name: "its migration phase", deploy: func() { s.helmDeployed(sampleChartVersion, true) }},
		{name: "values the plan changed", deploy: func() {
			s.helmDeployed(sampleChartVersion, false)
			s.editPlan(func(plan map[string]any) {
				plan["siteValues"].(map[string]any)["runtime"].(map[string]any)["replicaCount"] = 3
			})
		}},
	} {
		test.deploy()
		s.cluster.calls()
		s.fixture.clearRequests()
		_, _, err := s.apply()
		require.EqualError(t, err, refusal, test.name)
		require.Empty(t, s.fixture.writes(), test.name)
		require.NotContains(t, strings.Join(s.cluster.calls(), "\n"), " upgrade ", "%s: Helm does not touch the running plugin", test.name)
	}
}

func TestApplyMigratesAgainWhenTheReleaseDoesNotHoldThePlan(t *testing.T) {
	// The plugin runtime never proved the installation: it stays installed.
	s := planSample(t, false)
	s.fixture.activationRefusal = pmTestUnreachable
	_, _, err := s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")

	// Another chart version is deployed with the same values: both phases run,
	// and the complete migration Job of the earlier run is replaced.
	s.helmDeployed("1.2.2", false)
	s.cluster.calls()
	_, stderr, err := s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")
	require.Equal(t, []string{helmListRelease, kubectlGetJob, kubectlDeleteJob, s.helmMigrate(), kubectlGetJob, helmListRelease, s.helmRun(), kubectlRollout}, s.stepCalls())
	require.Equal(t, []string{pmStepSkipped, pmStepSkipped, pmStepSkipped, pmStepDone, pmStepDone, pmStepDone}, stepOutcomes(stderr))
	require.Contains(t, stderr, "Deleting job/sample-plugin-runtime-migration (complete) to run the migration again.\n")

	// The plan's chart is deployed, but a reviewer changed the site values since.
	s.helmDeployed(sampleChartVersion, false)
	s.editPlan(func(plan map[string]any) {
		plan["siteValues"].(map[string]any)["runtime"].(map[string]any)["replicaCount"] = 3
	})
	s.cluster.calls()
	_, _, err = s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")
	require.Equal(t, []string{helmListRelease, helmGetValues, kubectlGetJob, kubectlDeleteJob, s.helmMigrate(), kubectlGetJob, helmListRelease, helmGetValues, s.helmRun(), kubectlRollout}, s.stepCalls())

	// The release is in its migration phase, but the Job is gone: it runs again.
	s.helmDeployed(sampleChartVersion, true)
	s.cluster.remove(stubMigrationJob)
	s.cluster.calls()
	_, _, err = s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")
	require.Equal(t, []string{helmListRelease, helmGetValues, kubectlGetJob, s.helmMigrate(), kubectlGetJob, helmListRelease, helmGetValues, s.helmRun(), kubectlRollout}, s.stepCalls())

	// The plan's chart and values, but a release whose last upgrade failed: both phases run.
	s.helmDeployed(sampleChartVersion, false)
	s.cluster.put("helm-list", `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"failed","chart":"sample-plugin-`+sampleChartVersion+`"}]`)
	s.cluster.calls()
	_, _, err = s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")
	require.Equal(t, []string{helmListRelease, kubectlGetJob, kubectlDeleteJob, s.helmMigrate(), kubectlGetJob, helmListRelease, s.helmRun(), kubectlRollout}, s.stepCalls())
}

func TestApplyTouchesOnlyAFinishedMigrationJobOfItsRelease(t *testing.T) {
	// A run stopped at the activation; another chart version is deployed since, so the migration has to run again.
	s := planSample(t, false)
	s.fixture.activationRefusal = pmTestUnreachable
	_, _, err := s.apply()
	require.ErrorContains(t, err, "Activate the installation: failed: ")
	s.helmDeployed("1.2.2", false)
	job := `{"metadata":{"annotations":{"meta.helm.sh/release-name":"sample-plugin","meta.helm.sh/release-namespace":"stellwerk-plugins"}},"status":{}}`

	for _, test := range []struct {
		name, job, helmList, want string
	}{
		{name: "a Job of no release", job: `{"status":{"conditions":[{"type":"Complete","status":"True"}]}}`,
			want: `Migrate the database: failed: job/sample-plugin-runtime-migration in namespace stellwerk-plugins does not belong to release sample-plugin, Helm's annotations name release "" in namespace ""`},
		{name: "a running Job", job: job,
			want: "Migrate the database: failed: job/sample-plugin-runtime-migration is still running with other values than the plan's: another migration of release sample-plugin is under way; wait until it ends"},
		{name: "a release Helm is still upgrading", job: job, helmList: `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"pending-upgrade","chart":"sample-plugin-1.2.2"}]`,
			want: "nothing was changed: fix the failed checks (release)"},
	} {
		s.cluster.put(stubMigrationJob, test.job)
		if test.helmList != "" {
			s.cluster.put("helm-list", test.helmList)
		}
		s.cluster.calls()
		_, stderr, err := s.apply()
		require.ErrorContains(t, err, test.want, test.name)
		require.Equal(t, test.job, readTestFile(t, filepath.Join(s.cluster.dir, stubContext, stubMigrationJob)), "%s: the Job is left alone", test.name)
		require.NotContains(t, strings.Join(s.cluster.calls(), "\n"), " upgrade ", test.name)
		if test.helmList != "" {
			require.Contains(t, stderr, "Check release failed: release sample-plugin is pending-upgrade:")
			require.Contains(t, stderr, "use 'helm rollback' with a known good revision before retrying")
		}
	}
}

func TestApplyExplainsHowToRecoverAnInterruptedFirstInstall(t *testing.T) {
	s := planSample(t, false)
	s.cluster.put("helm-list", `[{"name":"sample-plugin","namespace":"stellwerk-plugins","status":"pending-install","chart":"sample-plugin-1.2.3-rc.1"}]`)

	_, stderr, err := s.apply()
	require.ErrorContains(t, err, "nothing was changed: fix the failed checks (release)")
	require.Contains(t, stderr, "wait if the Helm operation is still running")
	require.Contains(t, stderr, "use 'helm uninstall' before retrying")
	require.NotContains(t, stderr, "helm rollback")
	require.Empty(t, s.fixture.iam.requestLines())
	require.Empty(t, s.stepCalls())
}

func TestApplyRechecksTheExternalTLSSecretsFromTheReviewedValues(t *testing.T) {
	s := planSample(t, false)
	s.cluster.put(stubSecrets+sampleBackendTLS, "")
	s.cluster.put(stubSecrets+sampleUITLS, "")
	const backendOverride = "site-backend-tls"
	const uiOverride = "site-ui-tls"
	s.editPlan(func(plan map[string]any) {
		planValueAt(plan, "siteValues", "backendTLS", "issuerRef")["name"] = ""
		planValueAt(plan, "siteValues", "runtime", "ui", "gateway")["issuerName"] = ""
		planValueAt(plan, "siteValues", "runtime", "ui", "gateway")["certificateSecretName"] = uiOverride
		planValueAt(plan, "siteValues", "runtime")["pluginSecretFiles"] = []any{
			map[string]any{
				"name": "backend", "secretName": backendOverride, "mountPath": "/run/secrets/sample-tls",
				"items": []any{map[string]any{"key": "tls.crt", "path": "tls.crt"}, map[string]any{"key": "tls.key", "path": "tls.key"}},
			},
		}
	})

	_, stderr, err := s.apply()
	require.ErrorContains(t, err, "nothing was changed: fix the failed checks (backend-tls-secret, ui-tls-secret)")
	require.Contains(t, stderr, "get secrets "+backendOverride+" -o name")
	require.Contains(t, stderr, "get secrets "+uiOverride+" -o name")
	for _, check := range []string{checkBackendTLSSecret, checkUITLSSecret} {
		_, _, err := s.apply("--"+pluginApplySkipCheckFlag, check)
		require.ErrorContains(t, err, "check "+check+" cannot be skipped")
	}
	require.Empty(t, s.fixture.iam.requestLines())
	for _, request := range s.fixture.requestLines() {
		require.Equal(t, pmTestGetInstallations, request)
	}
	for _, call := range s.cluster.calls() {
		require.NotContains(t, call, "upgrade")
	}

	s.cluster.put(stubSecrets+backendOverride, "")
	s.cluster.put(stubSecrets+uiOverride, "")
	_, _, err = s.apply()
	require.NoError(t, err)
	require.Equal(t, cp.PluginInstallationStateActive, s.installation().State)
}

func TestApplyRefusesAnOverrideThatRemovesTheBackendTLSMount(t *testing.T) {
	s := planSample(t, false)
	s.cluster.put(stubSecrets+sampleBackendTLS, "")
	s.editPlan(func(plan map[string]any) {
		planValueAt(plan, "siteValues", "backendTLS", "issuerRef")["name"] = ""
		planValueAt(plan, "siteValues", "runtime")["pluginSecretFiles"] = []any{}
	})

	_, stderr, err := s.apply()
	require.ErrorContains(t, err, "nothing was changed: fix the failed checks (backend-tls-secret)")
	require.Contains(t, stderr, "runtime.pluginSecretFiles must mount one Secret with tls.crt and tls.key")
	require.Equal(t, []string{pmTestGetInstallations}, s.fixture.requestLines())
	require.Empty(t, s.fixture.iam.requestLines())
	require.Empty(t, s.stepCalls())
}

func TestApplyStopsBeforeTheIdentitiesOfTheFirstPlugin(t *testing.T) {
	s := planSample(t, true)

	stdout, stderr, err := s.apply()
	id := s.installation().InstallationId.String()
	require.EqualError(t, err, "Create the identities: failed: this is the first plugin of this Core: no installation records an admission checker to reuse. "+
		"Follow the first-plugin procedure: create the identities with 'octl plugin-manager create-identities "+id+" --workload-issuer "+pmTestIssuer+
		" --workload-namespace stellwerk-plugins --workload-service-account sample-plugin-runtime --workload-audience "+sampleAudience+" --reason <text>', "+
		"which shows the checker's token once, and configure that token in the Data Plane. Or pass --create-admission-checker --checker-token-out <file> to this command. "+
		"Then run the same command again: it continues with this step")
	require.Empty(t, stdout)
	require.Equal(t, []string{pmStepDone, pmStepDone}, stepOutcomes(stderr))
	require.Empty(t, s.fixture.iam.requestLines(), "IAM was not asked for anything")
	require.Empty(t, s.stepCalls(), "Helm was not run")
	require.Equal(t, cp.PluginInstallationStateInstalled, s.installation().State)

	// The operator follows the procedure by hand; apply then continues.
	_, _, err = pmRun(s.ctx, pmTestCmd, pmIdentitiesCmd, id, "--"+pluginManagerWorkloadIssuerFlag, pmTestIssuer, "--"+pluginManagerWorkloadNamespaceFlag, stubNamespace,
		"--"+pluginManagerWorkloadServiceAccountFlag, "sample-plugin-runtime", "--"+pluginManagerWorkloadAudienceFlag, sampleAudience, reasonArg, "first plugin")
	require.NoError(t, err)
	_, stderr, err = s.apply()
	require.NoError(t, err)
	require.Equal(t, []string{pmStepSkipped, pmStepSkipped, pmStepSkipped, pmStepDone, pmStepDone, pmStepDone, pmStepDone}, stepOutcomes(stderr))
}

func TestApplyCreatesTheAdmissionCheckerOnRequestAndKeepsItsTokenInAFile(t *testing.T) {
	s := planSample(t, true)
	tokenFile := filepath.Join(t.TempDir(), "admission-checker.token")

	_, _, err := s.apply(pmCreateChecker)
	require.ErrorContains(t, err, "if any flags in the group [create-admission-checker checker-token-out] are set they must all be set; missing [checker-token-out]")

	// A file that exists may hold the token of an earlier run: nothing is created over it.
	require.NoError(t, os.WriteFile(tokenFile, []byte("kept"), 0o600))
	_, _, err = s.apply(pmCreateChecker, pmCheckerToken, tokenFile)
	require.ErrorContains(t, err, "Create the identities: failed: --checker-token-out must name a new file: ")
	require.NotContains(t, s.fixture.iam.requestLines(), "POST "+pmIamPrincipals)
	require.NoError(t, os.Remove(tokenFile))
	s.fixture.iam.clearRequests()

	stdout, stderr, err := s.apply(pmCreateChecker, pmCheckerToken, tokenFile)
	require.NoError(t, err)
	require.Equal(t, []string{"GET " + pmIamBindings, "POST " + pmIamPrincipals}, s.fixture.iam.requestLines(), "the binding of the refused run is kept")
	info, err := os.Stat(tokenFile)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	token := readTestFile(t, tokenFile)
	require.Regexp(t, `^SU-[0-9a-f-]{36}$`, token, "the token and nothing else, ready to become a Secret")
	require.NotContains(t, stdout+stderr, token, "the token is never printed")
	checker := s.installation().AdmissionCheckerId.String()
	require.Contains(t, stderr, "The token of admission checker "+checker+" is in "+tokenFile+" and nowhere else.")
	require.Equal(t, cp.PluginInstallationStateActive, s.installation().State)

	// The next plugin's plan reuses the checker; the flag then creates nothing.
	s.helmDeployed(sampleChartVersion, false)
	require.Equal(t, checker, recordedAdmissionChecker([]cp.PluginInstallation{*s.installation()}))
	_, stderr, err = s.apply(pmCreateChecker, pmCheckerToken, filepath.Join(t.TempDir(), "unused.token"))
	require.NoError(t, err)
	require.Equal(t, pmStepSkipped, stepOutcomes(stderr)[2])
}

func TestApplyReusesTheCheckerCoreRecordsByThen(t *testing.T) {
	// The plan was written for the first plugin of the Core; another plugin was installed since.
	s := planSample(t, true)
	checker := pmOtherInstallation(s.fixture)
	tokenFile := filepath.Join(t.TempDir(), "admission-checker.token")

	_, _, err := s.apply(pmCreateChecker, pmCheckerToken, tokenFile)
	require.NoError(t, err)
	require.Equal(t, checker, *s.installation().AdmissionCheckerId)
	require.NotContains(t, s.fixture.iam.requestLines(), "POST "+pmIamPrincipals, "no second checker")
	require.NoFileExists(t, tokenFile)
}

func TestApplyKeepsTheTokenWhenCoreDoesNotRecordTheNewChecker(t *testing.T) {
	s := planSample(t, true)
	tokenFile := filepath.Join(t.TempDir(), "admission-checker.token")
	s.fixture.identityRefusal = pluginAdmissionCheckerNotPlatformPrincipal

	_, _, err := s.apply(pmCreateChecker, pmCheckerToken, tokenFile)
	require.Regexp(t, `^SU-`, readTestFile(t, tokenFile))
	created := regexp.MustCompile(`set identities\.admissionCheckerId to (\S+) in the plan`).FindStringSubmatch(err.Error())
	require.Len(t, created, 2, err.Error())
	require.NoError(t, uuid.Validate(created[1]))

	// With the checker in the plan the next run records it and creates no second one.
	s.fixture.identityRefusal = ""
	s.fixture.iam.clearRequests()
	s.editPlan(func(plan map[string]any) { plan["identities"].(map[string]any)["admissionCheckerId"] = created[1] })
	_, _, err = s.apply()
	require.NoError(t, err)
	require.Equal(t, []string{"GET " + pmIamBindings}, s.fixture.iam.requestLines())
	require.Equal(t, created[1], s.installation().AdmissionCheckerId.String())
}
