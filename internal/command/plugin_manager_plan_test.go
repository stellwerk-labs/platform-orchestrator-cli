package command

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
)

const (
	pmPlanCmd  = "plan"
	pmApplyCmd = "apply"

	// The site of the stub cluster.
	stubContext       = "reference"
	stubLaptopContext = "laptop"
	stubCoreNamespace = "platform-orchestrator"
	stubNamespace     = "stellwerk-plugins"
	stubConsoleOrigin = "https://console.example.test"
	stubGatewayClass  = "envoy"
	stubUIIssuer      = "console-issuer"
	stubPluginCA      = "plugin-ca"
	stubUIHost        = "sample.plugins.example.test"
	stubSecrets       = stubNamespace + "/secrets/"
	stubClusterIssuer = "_/clusterissuers.cert-manager.io/"
	stubGateways      = stubCoreNamespace + "/gateways.gateway.networking.k8s.io/_list"
	stubOpenID        = "raw/.well-known/openid-configuration"
	stubKubeSystem    = "_/namespaces/kube-system"
	stubClusterUID    = "6f1d6b0e-4c1a-4d55-9a62-0b8f5f3c9e11"

	// The sample chart follows the plugin chart contract.
	sampleChart         = "sample-plugin"
	sampleChartVersion  = "1.2.3-rc.1"
	samplePlugin        = "dev.example.sample"
	samplePluginVersion = "1.2.3"
	samplePackage       = "5555555555555555555555555555555555555555555555555555555555555555"
	sampleBackend       = "https://sample-plugin-runtime.stellwerk-plugins.svc:8443"
	sampleAudience      = "platform-orchestrator-plugin-workload"
	samplePullSecret    = sampleChart + "-images"
	sampleBackendTLS    = sampleChart + "-backend-tls"
	sampleUITLS         = sampleChart + "-ui-tls"
	sampleOCIReference  = "oci://registry.example.test/charts/sample-plugin@sha256:6666666666666666666666666666666666666666666666666666666666666666"

	kubectlInContext = "kubectl --context " + stubContext + " "

	stubVerifiedChart = "<verified chart>"
)

var verifiedChartPath = regexp.MustCompile(`\S*/octl-verified-chart-[0-9]+/chart\.tgz`)

// stubTool is kubectl and helm for tests: a cluster made of files under
// $STUB_CLUSTER.
//
//	calls                                  every call, one per line
//	fail                                   a call that contains this text fails
//	hang                                   a call that contains this text does not answer
//	current-context                        the kubeconfig
//	chart.tgz                              what 'helm pull' delivers
//	<context>/<namespace or _>/<resource>/<name>   an object; the content is its JSON
//	<context>/<namespace or _>/<resource>/_list    what listing the resource answers
//	<context>/raw/<path>                   what 'kubectl get --raw <path>' answers
//	<context>/helm-list, helm-values       what 'helm list' and 'helm get values' answer
//	<context>/migration-job-status         the status of the migration Job 'helm upgrade --install' creates (default:
//	                                       complete); that upgrade fails while the Job exists, as Helm does
//	deployed-chart, deployed-chart-path    the chart 'helm upgrade' was handed last, and its path
//
// A call without the context of a cluster finds nothing and fails, so every
// test also proves that the context is passed.
const stubTool = `#!/bin/sh
tool=$(basename "$0")
echo "$tool $*" >> "$STUB_CLUSTER/calls"
if [ -e "$STUB_CLUSTER/fail" ]; then
  case "$tool $*" in *"$(cat "$STUB_CLUSTER/fail")"*) echo "error: the stub was told to fail" >&2; exit 1 ;; esac
fi
if [ "$tool" = helm ] && env | grep -q '^HELM_KUBE'; then
  echo "error: helm would talk to the cluster of $(env | grep '^HELM_KUBE' | tr '\n' ' ')" >&2; exit 1
fi
if [ -e "$STUB_CLUSTER/hang" ]; then
  case "$tool $*" in *"$(cat "$STUB_CLUSTER/hang")"*) exec sleep 30 ;; esac
fi
case "$tool $1" in
  "kubectl config") cat "$STUB_CLUSTER/$2"; exit ;;
  "helm pull") cp "$STUB_CLUSTER/chart.tgz" "$4/"; exit ;;
esac
context=; previous=
for arg in "$@"; do
  case "$previous" in --context|--kube-context) context=$arg ;; esac
  previous=$arg
done
root="$STUB_CLUSTER/$context"
if [ -z "$context" ] || [ ! -d "$root" ]; then
  echo "error: $tool was called without the context of a cluster: $*" >&2; exit 64
fi
case "$tool" in
  kubectl)
    shift 2
    namespace=_
    if [ "$1" = -n ]; then namespace=$2; shift 2; fi
    if [ "$1" = delete ]; then rm -f "$root/$namespace/$2/$3"; exit; fi
    [ "$1" = get ] || exit 0
    if [ "$2" = --raw ]; then cat "$root/raw$3"; exit; fi
    resource=$2; name=$3
    [ "$name" = -o ] && name=_list
    file="$root/$namespace/$resource/$name"
    if [ -e "$file" ]; then
      case "$*" in *"-o json") cat "$file" ;; *) echo "$resource/$name" ;; esac
    elif [ "$name" = _list ]; then
      echo '{"items":[]}'
    elif [ "${*%--ignore-not-found -o json}" != "$*" ]; then
      exit 0
    else
      echo "Error from server (NotFound): $resource \"$name\" not found" >&2; exit 1
    fi ;;
  helm)
    shift 2
    if [ "$1" = upgrade ]; then
      release=$2; [ "$2" = --install ] && release=$3
      case "$release" in ""|*[!a-z0-9.-]*|[!a-z0-9]*|*[!a-z0-9]) echo "Error: invalid release name \"$release\"" >&2; exit 1 ;; esac
      [ ${#release} -le 53 ] || { echo "Error: release name \"$release\" exceeds max length of 53" >&2; exit 1; }
    fi
    case "$1 $2" in
      "list "*) cat "$root/helm-list" 2>/dev/null || echo '[]' ;;
      "get values") cat "$root/helm-values" ;;
      "upgrade --install")
        job="$root/$6/jobs.batch/$3-runtime-migration"
        if [ -e "$job" ]; then echo "Error: UPGRADE FAILED: cannot patch \"$3-runtime-migration\" with kind Job: spec.template: field is immutable" >&2; exit 1; fi
        cp "$4" "$STUB_CLUSTER/deployed-chart"; echo "$4" > "$STUB_CLUSTER/deployed-chart-path"
        mkdir -p "$(dirname "$job")"
        status=$(cat "$root/migration-job-status" 2>/dev/null || echo '{"conditions":[{"type":"Complete","status":"True"}]}')
        echo '{"metadata":{"annotations":{"meta.helm.sh/release-name":"'"$3"'","meta.helm.sh/release-namespace":"'"$6"'"}},"status":'"$status"'}' > "$job" ;;
      "upgrade "*) cp "$3" "$STUB_CLUSTER/deployed-chart"; echo "$3" > "$STUB_CLUSTER/deployed-chart-path" ;;
    esac ;;
esac
`

// stubSite is what a site ready for the sample plugin has in its cluster.
var stubSite = map[string]string{
	stubKubeSystem: `{"metadata":{"uid":"` + stubClusterUID + `"}}`,
	stubOpenID:     `{"issuer":"` + pmTestIssuer + `"}`,
	stubCoreNamespace + "/configmaps/_list": `{"items":[
		{"data":{"SERVER_BASE_URL":"https://api.example.test","UI_HOST_URL":"` + stubConsoleOrigin + `"}},
		{"data":{"SERVER_BASE_URL":"https://api.example.test","UI_HOST_URL":"` + stubConsoleOrigin + `"}},
		{"data":{"BASE_URL":"https://api.example.test"}}]}`,
	stubGateways: `{"items":[
		{"metadata":{"name":"platform-orchestrator-backend-gateway"},"spec":{"gatewayClassName":"` + stubGatewayClass + `","listeners":[{"tls":{"certificateRefs":[{"name":"api-tls"}]}}]}},
		{"metadata":{"name":"platform-orchestrator-frontend-gateway"},"spec":{"gatewayClassName":"` + stubGatewayClass + `","listeners":[{"name":"http"},{"name":"https","tls":{"certificateRefs":[{"name":"console-tls"}]}}]}}]}`,
	stubCoreNamespace + "/certificates.cert-manager.io/console-tls":                 `{"spec":{"issuerRef":{"name":"` + stubUIIssuer + `","kind":"ClusterIssuer"}}}`,
	"_/namespaces/" + stubNamespace:                                                 "",
	stubSecrets + samplePullSecret:                                                  "",
	stubSecrets + pluginGatewayPublicKeySecret:                                      "",
	stubSecrets + pluginCoreAPICASecret:                                             "",
	"_/customresourcedefinitions.apiextensions.k8s.io/certificates.cert-manager.io": "",
	"_/customresourcedefinitions.apiextensions.k8s.io/clusters.postgresql.cnpg.io":  "",
	stubClusterIssuer + stubPluginCA:                                                "",
	stubClusterIssuer + stubUIIssuer:                                                "",
	"_/gatewayclasses.gateway.networking.k8s.io/" + stubGatewayClass:                "",
}

type stubCluster struct {
	t   *testing.T
	dir string
}

// newStubCluster puts the stub kubectl and helm first on PATH and gives them
// the reference cluster, which is also the current context.
func newStubCluster(t *testing.T) *stubCluster {
	t.Helper()
	c := &stubCluster{t: t, dir: t.TempDir()}
	for _, tool := range []string{"kubectl", "helm"} {
		c.write("bin/"+tool, stubTool)
		require.NoError(t, os.Chmod(filepath.Join(c.dir, "bin", tool), 0o700)) //nolint:gosec // G302: the stub must be executable
	}
	t.Setenv("PATH", filepath.Join(c.dir, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("STUB_CLUSTER", c.dir)
	c.write("current-context", stubContext+"\n")
	for object, content := range stubSite {
		c.put(object, content)
	}
	return c
}

func (c *stubCluster) write(path, content string) {
	c.t.Helper()
	path = filepath.Join(c.dir, path)
	require.NoError(c.t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(c.t, os.WriteFile(path, []byte(content), 0o600)) //nolint:gosec // G703: a path inside the test's own directory
}

// put creates or replaces an object of the reference cluster.
func (c *stubCluster) put(object, content string) { c.write(stubContext+"/"+object, content) }

func (c *stubCluster) remove(object string) {
	c.t.Helper()
	require.NoError(c.t, os.Remove(filepath.Join(c.dir, stubContext, object)))
}

// failing makes every call that contains the text fail; "" heals.
func (c *stubCluster) failing(call string) {
	c.t.Helper()
	if call == "" {
		require.NoError(c.t, os.Remove(filepath.Join(c.dir, "fail")))
		return
	}
	c.write("fail", call)
}

// calls returns the calls since the last time it was asked. The private
// copy of the chart that apply verified is named stubVerifiedChart.
func (c *stubCluster) calls() []string {
	c.t.Helper()
	log := filepath.Join(c.dir, "calls")
	if _, err := os.Stat(log); os.IsNotExist(err) {
		return nil
	}
	calls := strings.Split(strings.TrimSpace(verifiedChartPath.ReplaceAllString(readTestFile(c.t, log), stubVerifiedChart)), "\n")
	require.NoError(c.t, os.Remove(log))
	return calls
}

func readTestFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a file the test itself named
	require.NoError(t, err)
	return string(raw)
}

var sampleChartFiles = map[string]string{
	pluginChartMetadataFile: "apiVersion: v2\nname: " + sampleChart + "\nversion: " + sampleChartVersion + `
dependencies:
- alias: runtime
  name: native-plugin-runtime
  version: '>=0.2.0-0 <0.3.0'
`,
	pluginChartValuesFile: `runtime:
  installationId: ""
  workloadIdentity:
    audience: ` + sampleAudience + `
  ui:
    enabled: true
    gateway:
      enabled: true
      certificateSecretName: ` + sampleUITLS + `
  pluginSecretFiles:
    - name: backend-tls
      secretName: ` + sampleBackendTLS + `
      mountPath: /run/secrets/sample-tls
      items:
        - key: tls.crt
          path: tls.crt
        - key: tls.key
          path: tls.key
  plugin:
    id: ` + samplePlugin + `
    version: ` + samplePluginVersion + `
    port: 8443
  package:
    manifestSHA256: "` + samplePackage + "\"\n",
	pluginChartRegistrationManifestFile: `{"id":"` + samplePlugin + `","version":"` + samplePluginVersion + `"}`,
}

// samplePluginManifest is the plugin manifest of the sample package. It
// brings the licence trust of one issuer with two keys, the second without end.
const samplePluginManifest = `{"entitlement":{"features":["sample"],"limits":[],"mode":"required","trust":{"issuers":[{"id":"example","keys":[` +
	`{"kid":"c2FtcGxlLTIwMjY","public_key_pem":"-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAazPqURlgC8DAl0Ukw/Lcv5E2eZHM3HpG3vFD+4SDYfA=\n-----END PUBLIC KEY-----\n",` +
	`"purposes":["grant","revocation"],"valid_from":1792022400,"valid_until":1823558400},` +
	`{"kid":"c2FtcGxlLTIwMjc","public_key_pem":"-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEAIP4awnzchfs/XmyNgSQq2JRi5sPLDlzPC4wlIbotDOw=\n-----END PUBLIC KEY-----\n",` +
	`"purposes":["grant","revocation"],"valid_from":1823558400,"valid_until":0}],"plugin_ids":["` + samplePlugin + `"]}],"schema_version":1,"trust_class":"production"}},` +
	`"pluginId":"` + samplePlugin + `","pluginVersion":"` + samplePluginVersion + `","schemaVersion":1}` + "\n"

// withPluginManifest makes the sample chart ship a plugin manifest and pin
// its SHA-256 in values.yaml, as packaging a plugin chart does.
func withPluginManifest(manifest string) map[string]string {
	return map[string]string{
		pluginChartPluginManifestFile: manifest,
		pluginChartValuesFile:         strings.Replace(sampleChartFiles[pluginChartValuesFile], samplePackage, fmt.Sprintf("%x", sha256.Sum256([]byte(manifest))), 1),
	}
}

// sampleChartWith returns the files of the sample chart. A replacement
// changes or adds one of its files; an empty one removes it.
func sampleChartWith(replace map[string]string) map[string]string {
	files := maps.Clone(sampleChartFiles)
	for name, content := range replace {
		if content == "" {
			delete(files, name)
		} else {
			files[name] = content
		}
	}
	return files
}

// archiveSampleChart packs the sample chart, with replacements, the way
// 'helm package' does: every file in the directory named after the chart.
func archiveSampleChart(t *testing.T, replace map[string]string) string {
	t.Helper()
	var entries [][2]string
	for name, content := range sampleChartWith(replace) {
		entries = append(entries, [2]string{sampleChart + "/" + name, content})
	}
	return packChart(t, entries...)
}

// packChart writes a chart archive of the entries, name and content.
func packChart(t *testing.T, entries ...[2]string) string {
	t.Helper()
	var packed bytes.Buffer
	zipped := gzip.NewWriter(&packed)
	archive := tar.NewWriter(zipped)
	for _, entry := range entries {
		require.NoError(t, archive.WriteHeader(&tar.Header{Name: entry[0], Mode: 0o600, Size: int64(len(entry[1]))}))
		_, err := archive.Write([]byte(entry[1]))
		require.NoError(t, err)
	}
	require.NoError(t, archive.Close())
	require.NoError(t, zipped.Close())
	return writeTestFile(t, sampleChart+"-"+sampleChartVersion+".tgz", packed.String())
}

// fileSHA256 is the SHA-256 of a file the test wrote, as plan records it.
func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	return fmt.Sprintf("%x", sha256.Sum256([]byte(readTestFile(t, path))))
}

// pmPlan plans the sample plugin's installation from a chart.
func pmPlan(t *testing.T, ctx context.Context, chart string, extra ...string) (installPlan, string, error) {
	t.Helper()
	stdout, stderr, err := pmRun(ctx, append([]string{pmTestCmd, pmPlanCmd, chart, "--" + pluginPlanUIHostFlag, stubUIHost, "--" + pluginPlanPluginCAIssuerFlag, stubPluginCA}, extra...)...)
	var plan installPlan
	if err == nil {
		require.NoError(t, yaml.Unmarshal([]byte(stdout), &plan))
	}
	return plan, stderr, err
}

func planCheckNamed(t *testing.T, plan installPlan, name string) planCheck {
	t.Helper()
	for _, check := range plan.Checks {
		if check.Name == name {
			return check
		}
	}
	require.Fail(t, "the plan has no check "+name)
	return planCheck{}
}

// pmOtherInstallation gives Core an installation of another plugin, whose
// admission checker the next plugin reuses.
func pmOtherInstallation(fixture *pluginManagerServer) uuid.UUID {
	checker := uuid.MustParse(pmTestAdmissionChecker)
	fixture.installations = append(fixture.installations, &cp.PluginInstallation{InstallationId: uuid.New(), PluginId: pmTestPlugin, PackageSha256: pmTestPackage,
		State: cp.PluginInstallationStateActive, BackendUrl: pmTestBackend, AdmissionCheckerId: &checker, Organizations: []cp.PluginEnablement{}})
	return checker
}

func TestPlanDescribesTheInstallationFromTheChartAndTheCluster(t *testing.T) {
	fixture, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	checker := pmOtherInstallation(fixture)
	chart := archiveSampleChart(t, nil)
	// An earlier plan file, readable by everyone.
	file := writeTestFile(t, "plan.yaml", "an earlier plan")
	require.NoError(t, os.Chmod(file, 0o644)) //nolint:gosec // G302: the test needs a file others can read

	stdout, stderr, err := pmRun(ctx, pmTestCmd, pmPlanCmd, chart, "--"+pluginPlanUIHostFlag, stubUIHost, "--"+pluginPlanPluginCAIssuerFlag, stubPluginCA, "--"+pluginPlanOutFlag, file)
	require.NoError(t, err)
	require.Empty(t, stdout)
	require.Contains(t, stderr, "Plan written to "+file+". Review it, then run 'octl plugin-manager apply "+file+" --reason <text>'.")
	require.Contains(t, stderr, "The package brings no licence trust: Core verifies the plugin's licences against its operator trust file.\n")
	info, err := os.Stat(file)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	plan, err := readInstallPlan(file)
	require.NoError(t, err)

	ok := func(name, detail string) planCheck { return planCheck{Name: name, OK: true, Detail: detail} }
	require.Equal(t, installPlan{
		SchemaVersion: 1, CoreAPIURL: os.Getenv("PO_API_URL"), KubeContext: stubContext, ClusterUID: stubClusterUID,
		Chart:   planChart{Reference: chart, Name: sampleChart, Version: sampleChartVersion, SHA256: fileSHA256(t, chart)},
		Plugin:  planPlugin{ID: samplePlugin, Version: samplePluginVersion, ManifestSHA256: samplePackage},
		Release: sampleChart, Namespace: stubNamespace, BackendURL: sampleBackend, UIOrigin: "https://" + stubUIHost,
		Identities:   planIdentities{WorkloadIssuer: pmTestIssuer, ServiceAccount: "sample-plugin-runtime", Audience: sampleAudience, AdmissionCheckerID: checker.String()},
		LicenceTrust: planLicenceTrust{Source: cp.PluginInstallationEntitlementTrustSourceOperatorFile},
		SiteValues: map[string]any{
			"backendTLS": map[string]any{"issuerRef": map[string]any{"name": stubPluginCA}},
			"runtime": map[string]any{
				"images":           map[string]any{"pullSecrets": []any{map[string]any{"name": samplePullSecret}}},
				"workloadIdentity": map[string]any{"gateway": map[string]any{"url": os.Getenv("PO_API_URL")}},
				"ui": map[string]any{
					"consoleOrigin": stubConsoleOrigin,
					"gateway":       map[string]any{"className": stubGatewayClass, "hostname": stubUIHost, "issuerName": stubUIIssuer},
				},
			},
		},
		Checks: []planCheck{
			ok(checkPluginManager, "the Plugin Manager answers and the plugin host is on"),
			ok(checkNamespace, "namespaces stellwerk-plugins"),
			ok(checkPullSecret, "secrets sample-plugin-images"),
			ok(checkGatewayPublicKey, "secrets plugin-gateway-public-key-v1"),
			ok(checkCoreAPICA, "secrets core-api-ca-v1"),
			ok(checkCertManager, "customresourcedefinitions.apiextensions.k8s.io certificates.cert-manager.io"),
			ok(checkCloudNativePG, "customresourcedefinitions.apiextensions.k8s.io clusters.postgresql.cnpg.io"),
			ok(checkPluginCAIssuer, "clusterissuers.cert-manager.io plugin-ca"),
			ok(checkUIIssuer, "clusterissuers.cert-manager.io console-issuer"),
			ok(checkGatewayClass, "gatewayclasses.gateway.networking.k8s.io envoy"),
			ok(checkRelease, "namespace stellwerk-plugins has no release sample-plugin"),
			ok(checkInstallation, "dev.example.sample has no installation"),
		},
	}, plan)

	require.Equal(t, []string{pmTestGetInstallations}, fixture.requestLines(), "the plan reads Core and changes nothing")
	require.Empty(t, fixture.iam.requestLines())
	calls := cluster.calls()
	require.Equal(t, "kubectl config current-context", calls[0])
	require.Equal(t, []string{
		kubectlInContext + "get namespaces kube-system -o json",
		kubectlInContext + "get --raw /.well-known/openid-configuration",
		kubectlInContext + "-n platform-orchestrator get configmaps -o json",
		kubectlInContext + "-n platform-orchestrator get gateways.gateway.networking.k8s.io -o json",
		kubectlInContext + "-n platform-orchestrator get certificates.cert-manager.io console-tls -o json",
	}, calls[1:6])
	for _, call := range calls[6 : len(calls)-1] {
		require.Regexp(t, "^"+kubectlInContext+`(-n stellwerk-plugins )?get \S+ \S+ -o name$`, call, "a check only reads, in the plan's context")
	}
	require.Equal(t, helmListRelease, calls[len(calls)-1])
}

func TestPlanReadsAChartArchiveAndAPinnedOCIReference(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	archive := archiveSampleChart(t, nil)

	fromArchive, _, err := pmPlan(t, ctx, archive)
	require.NoError(t, err)
	require.Equal(t, planChart{Reference: archive, Name: sampleChart, Version: sampleChartVersion, SHA256: fileSHA256(t, archive)}, fromArchive.Chart)
	require.Equal(t, planPlugin{ID: samplePlugin, Version: samplePluginVersion, ManifestSHA256: samplePackage}, fromArchive.Plugin)
	cluster.calls()

	cluster.write("chart.tgz", readTestFile(t, archive))
	fromRegistry, _, err := pmPlan(t, ctx, sampleOCIReference)
	require.NoError(t, err)
	require.Regexp(t, "^helm pull "+sampleOCIReference+" --destination ", cluster.calls()[0])
	require.Equal(t, sampleOCIReference, fromRegistry.Chart.Reference)
	fromRegistry.Chart.Reference = archive
	require.Equal(t, fromArchive, fromRegistry, "the registry delivers the same chart")

	_, _, err = pmPlan(t, ctx, "oci://registry.example.test/charts/sample-plugin:1.2.3")
	require.EqualError(t, err, "chart reference oci://registry.example.test/charts/sample-plugin:1.2.3 is not pinned by digest: a tag can move between plan and apply, use oci://<registry>/<chart>@sha256:<digest>")
	require.Empty(t, cluster.calls(), "an unpinned reference is never pulled")
}

func TestPlanFlagsOverrideWhatTheClusterSays(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	// The laptop context has only its identity: nothing below is read from the reference cluster.
	cluster.write(stubLaptopContext+"/"+stubKubeSystem, `{"metadata":{"uid":"laptop-uid"}}`)

	plan, _, err := pmPlan(t, ctx, archiveSampleChart(t, nil),
		"--"+pluginPlanKubeContextFlag, stubLaptopContext, "--"+pluginPlanNamespaceFlag, "plugins", "--"+pluginPlanReleaseFlag, "sample",
		"--"+pluginPlanPullSecretFlag, "registry-credentials", "--"+pluginManagerWorkloadIssuerFlag, "https://issuer.example.test",
		"--"+pluginPlanConsoleOriginFlag, "https://console.other.test", "--"+pluginPlanGatewayClassFlag, "cilium", "--"+pluginPlanUIIssuerFlag, "letsencrypt")
	require.NoError(t, err)
	require.Equal(t, stubLaptopContext, plan.KubeContext)
	require.Equal(t, "laptop-uid", plan.ClusterUID)
	require.Equal(t, "sample", plan.Release)
	require.Equal(t, "plugins", plan.Namespace)
	require.Equal(t, "https://sample-runtime.plugins.svc:8443", plan.BackendURL)
	require.Equal(t, planIdentities{WorkloadIssuer: "https://issuer.example.test", ServiceAccount: "sample-runtime", Audience: sampleAudience}, plan.Identities)
	runtime := plan.SiteValues["runtime"].(map[string]any)
	require.Equal(t, map[string]any{"pullSecrets": []any{map[string]any{"name": "registry-credentials"}}}, runtime["images"])
	require.Equal(t, map[string]any{
		"consoleOrigin": "https://console.other.test",
		"gateway":       map[string]any{"className": "cilium", "hostname": stubUIHost, "issuerName": "letsencrypt"},
	}, runtime["ui"])
	calls := cluster.calls()
	require.Equal(t, "kubectl --context laptop get namespaces kube-system -o json", calls[0])
	for _, call := range calls[1 : len(calls)-1] {
		require.Regexp(t, `^kubectl --context laptop (-n plugins )?get \S+ \S+ -o name$`, call, "only the checks read the cluster, in the named context")
	}
	require.Equal(t, "helm --kube-context laptop list --deployed --failed --pending --superseded --uninstalled --uninstalling -n plugins --filter ^sample$ -o json", calls[len(calls)-1])
}

func TestPlanNamesTheFlagForWhatItCannotDiscover(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	chart := archiveSampleChart(t, nil)
	gateway := func(spec string) string {
		return `{"items":[{"metadata":{"name":"platform-orchestrator-frontend-gateway"},"spec":` + spec + `}]}`
	}
	for name, test := range map[string]struct {
		object, content string
		want            string
	}{
		"no issuer discovery": {object: stubOpenID, content: "{}",
			want: "cannot discover the ServiceAccount token issuer; name it with --workload-issuer: the cluster's OpenID configuration names no issuer"},
		"no Console origin": {object: stubCoreNamespace + "/configmaps/_list", content: `{"items":[{"data":{"PORT":"8080"}}]}`,
			want: "cannot discover the Console origin; name it with --console-origin: no ConfigMap in namespace platform-orchestrator has the key UI_HOST_URL"},
		"two Console origins": {object: stubCoreNamespace + "/configmaps/_list", content: `{"items":[{"data":{"UI_HOST_URL":"https://a.test"}},{"data":{"UI_HOST_URL":"https://b.test/"}}]}`,
			want: "cannot discover the Console origin; name it with --console-origin: the ConfigMaps in namespace platform-orchestrator disagree on UI_HOST_URL: https://a.test, https://b.test"},
		"no Console Gateway": {object: stubGateways, content: `{"items":[]}`,
			want: "cannot discover the GatewayClass; name it with --gateway-class: namespace platform-orchestrator has 0 Gateways named *-frontend-gateway with a class, expected one"},
		"Console Gateway without TLS": {object: stubGateways, content: gateway(`{"gatewayClassName":"envoy","listeners":[{"name":"http"}]}`),
			want: "cannot discover the issuer of the UI certificate; name it with --ui-issuer: the Console Gateway terminates TLS without a certificate reference"},
		"namespaced issuer": {object: stubCoreNamespace + "/certificates.cert-manager.io/console-tls", content: `{"spec":{"issuerRef":{"name":"local","kind":"Issuer"}}}`,
			want: `cannot discover the issuer of the UI certificate; name it with --ui-issuer: certificate console-tls is issued by Issuer "local", not by a ClusterIssuer the plugin namespace can use`},
	} {
		t.Run(name, func(t *testing.T) {
			newStubCluster(t).put(test.object, test.content)
			_, _, err := pmPlan(t, ctx, chart)
			require.EqualError(t, err, test.want)
		})
	}

	t.Run("no current context", func(t *testing.T) {
		cluster := newStubCluster(t)
		require.NoError(t, os.Remove(filepath.Join(cluster.dir, "current-context")))
		_, _, err := pmPlan(t, ctx, chart)
		require.ErrorContains(t, err, "cannot tell the current kube context; name one with --kube-context: kubectl config current-context: ")
	})
}

func TestPlanRefusesAChartOutsideTheContract(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	for name, test := range map[string]struct {
		replace map[string]string
		want    string
	}{
		"no registration manifest": {replace: map[string]string{pluginChartRegistrationManifestFile: ""}, want: "files/registration-manifest.json is missing"},
		"manifest is not JSON":     {replace: map[string]string{pluginChartRegistrationManifestFile: "id: sample"}, want: "files/registration-manifest.json is not JSON"},
		"registration manifest of another plugin": {replace: map[string]string{pluginChartRegistrationManifestFile: `{"id":"dev.example.other","version":"` + samplePluginVersion + `"}`},
			want: "files/registration-manifest.json is dev.example.other 1.2.3, not runtime.plugin.id and .version"},
		"no runtime alias": {replace: map[string]string{pluginChartMetadataFile: "name: sample-plugin\nversion: 1.2.3\ndependencies:\n- name: native-plugin-runtime\n"},
			want: "Chart.yaml has no dependency with the alias runtime"},
		"values of another kind of chart": {replace: map[string]string{pluginChartValuesFile: "replicaCount: 1\nruntime:\n  package:\n    manifestSHA256: abc\n"},
			want: "values.yaml lacks runtime.plugin.id; values.yaml lacks runtime.plugin.version; values.yaml lacks runtime.plugin.port; " +
				"values.yaml has no runtime.package.manifestSHA256 of 64 hex characters; values.yaml lacks runtime.workloadIdentity.audience; values.yaml lacks runtime.ui.enabled; " +
				"files/registration-manifest.json is dev.example.sample 1.2.3, not runtime.plugin.id and .version"},
		"plugin manifest of another package": {replace: map[string]string{pluginChartPluginManifestFile: samplePluginManifest},
			want: fmt.Sprintf("files/plugin-manifest.json has SHA-256 %x, not runtime.package.manifestSHA256", sha256.Sum256([]byte(samplePluginManifest)))},
		"plugin manifest of another plugin": {replace: withPluginManifest(strings.Replace(samplePluginManifest, `"pluginId":"`+samplePlugin, `"pluginId":"dev.example.other`, 1)),
			want: "files/plugin-manifest.json is dev.example.other 1.2.3, not runtime.plugin.id and .version"},
		"plugin manifest of another version": {replace: withPluginManifest(strings.Replace(samplePluginManifest, `"pluginVersion":"`+samplePluginVersion, `"pluginVersion":"1.2.4`, 1)),
			want: "files/plugin-manifest.json is dev.example.sample 1.2.4, not runtime.plugin.id and .version"},
		"a licence trust key without a public key": {replace: withPluginManifest(strings.Replace(samplePluginManifest, `"public_key_pem":"-----BEGIN`, `"public_key_pem":"BEGIN`, 1)),
			want: "files/plugin-manifest.json: key c2FtcGxlLTIwMjY of issuer example has no PEM public key"},
		"plugin manifest is not JSON": {replace: withPluginManifest("pluginId: " + samplePlugin + "\n"),
			want: "files/plugin-manifest.json: invalid character 'p' looking for beginning of value"},
	} {
		t.Run(name, func(t *testing.T) {
			chart := archiveSampleChart(t, test.replace)
			_, _, err := pmPlan(t, ctx, chart)
			require.EqualError(t, err, "chart "+chart+" does not follow the plugin chart contract: "+test.want)
		})
	}

	_, _, err := pmPlan(t, ctx, writeTestFile(t, "notes.txt", "not a chart"))
	require.ErrorContains(t, err, "notes.txt is no chart archive (.tgz)")
	directory := t.TempDir()
	_, _, err = pmPlan(t, ctx, directory)
	require.EqualError(t, err, "chart "+directory+" is a directory: plan the archive 'helm package' makes of it, so that apply deploys exactly the reviewed bytes")
	require.Empty(t, cluster.calls(), "a refused chart reads nothing from the cluster")
}

func TestPlanShowsTheLicenceTrustOfThePluginManifest(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	newStubCluster(t)

	plan, stderr, err := pmPlan(t, ctx, archiveSampleChart(t, withPluginManifest(samplePluginManifest)))
	require.NoError(t, err)
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(samplePluginManifest)))
	require.Equal(t, planPlugin{ID: samplePlugin, Version: samplePluginVersion, ManifestSHA256: digest, HasPluginManifest: true}, plan.Plugin)
	require.Equal(t, planLicenceTrust{Source: cp.PluginInstallationEntitlementTrustSourcePackage, TrustClass: "production", Issuers: []planTrustIssuer{{
		ID: "example", PluginIDs: []string{samplePlugin}, Keys: []planTrustKey{
			// The fingerprints openssl prints for the two keys.
			{KID: "c2FtcGxlLTIwMjY", PublicKeySHA256: "5618acdafe13c84ec8e64c0dc6d7eef2c8c69e73e6a0a49ac88070c31c5f9cf7", ValidFrom: "2026-10-15T00:00:00Z", ValidUntil: "2027-10-15T00:00:00Z"},
			{KID: "c2FtcGxlLTIwMjc", PublicKeySHA256: "9ff09b4fcacd7332251d335ffc50f16b7d9ebcf9ec67f50140dae39c4a135cf0", ValidFrom: "2027-10-15T00:00:00Z"},
		},
	}}}, plan.LicenceTrust)
	require.Contains(t, stderr, "The package brings licence trust: review licenceTrust in the plan. Once the installation is active, "+
		"Core verifies the plugin's licences against it instead of its operator trust file: import them after 'apply'.\n")
}

func TestPlanReadsAChartArchiveAsHelmDoes(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	newStubCluster(t)
	values, withoutUI := sampleChartFiles[pluginChartValuesFile], strings.Replace(sampleChartFiles[pluginChartValuesFile], "enabled: true", "enabled: false", 1)
	// archive is the sample chart with values.yaml replaced by the entries.
	archive := func(entries ...[2]string) string {
		for name, content := range sampleChartFiles {
			if name != pluginChartValuesFile {
				entries = append(entries, [2]string{sampleChart + "/" + name, content})
			}
		}
		return packChart(t, entries...)
	}

	plan, _, err := pmPlan(t, ctx, archive([2]string{sampleChart + "/./values.yaml", withoutUI}))
	require.NoError(t, err)
	require.Empty(t, plan.UIOrigin, "Helm reads sample-plugin/./values.yaml as values.yaml")

	for name, test := range map[string]struct {
		entries [][2]string
		want    string
	}{
		"a file twice":           {entries: [][2]string{{sampleChart + "/values.yaml", values}, {sampleChart + "/./values.yaml", withoutUI}}, want: "has values.yaml twice"},
		"a parent directory":     {entries: [][2]string{{sampleChart + "/values.yaml", values}, {sampleChart + "/../values.yaml", withoutUI}}, want: `has an entry outside its chart directory: "sample-plugin/../values.yaml"`},
		"an absolute path":       {entries: [][2]string{{sampleChart + "/values.yaml", values}, {sampleChart + "//etc/values.yaml", withoutUI}}, want: `has an entry outside its chart directory: "sample-plugin//etc/values.yaml"`},
		"a file above the limit": {entries: [][2]string{{sampleChart + "/values.yaml", values + strings.Repeat(" ", pluginChartFileLimit)}}, want: "is larger than 4 MiB"},
	} {
		chart := archive(test.entries...)
		_, _, err := pmPlan(t, ctx, chart)
		require.ErrorContains(t, err, test.want, name)
	}
}

func TestPlanCutsOffAToolThatDoesNotAnswer(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	newStubCluster(t).write("hang", "get --raw")
	bound := pluginToolTimeout
	pluginToolTimeout = 100 * time.Millisecond
	t.Cleanup(func() { pluginToolTimeout = bound })

	_, _, err := pmPlan(t, ctx, archiveSampleChart(t, nil))
	require.ErrorContains(t, err, kubectlInContext+"get --raw /.well-known/openid-configuration: context deadline exceeded")
}

func TestPlanRequiresWhatItCannotDiscoverSafely(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	newStubCluster(t)

	_, _, err := pmRun(ctx, pmTestCmd, pmPlanCmd, archiveSampleChart(t, nil), "--"+pluginPlanPluginCAIssuerFlag, stubPluginCA)
	require.EqualError(t, err, "chart sample-plugin serves a UI: name its host with --ui-host")
}

func TestPlanForAChartWithoutUINeedsNoUISite(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	chart := archiveSampleChart(t, map[string]string{pluginChartValuesFile: strings.Replace(sampleChartFiles[pluginChartValuesFile], "enabled: true", "enabled: false", 1)})

	stdout, _, err := pmRun(ctx, pmTestCmd, pmPlanCmd, chart, "--"+pluginPlanPluginCAIssuerFlag, stubPluginCA)
	require.NoError(t, err)
	var plan installPlan
	require.NoError(t, yaml.Unmarshal([]byte(stdout), &plan))
	require.Empty(t, plan.UIOrigin)
	require.NotContains(t, plan.SiteValues["runtime"], "ui")
	require.Equal(t, planCheck{Name: checkUIIssuer, OK: true, Detail: "the site values name none"}, planCheckNamed(t, plan, checkUIIssuer))
	require.Equal(t, planCheck{Name: checkGatewayClass, OK: true, Detail: "the site values name none"}, planCheckNamed(t, plan, checkGatewayClass))
	require.NotContains(t, strings.Join(cluster.calls(), "\n"), stubCoreNamespace, "Core's Console objects are not read")
}

func TestPlanUsesExistingTLSSecretsWithoutCertManager(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	cluster.put(stubSecrets+sampleBackendTLS, "")
	cluster.put(stubSecrets+sampleUITLS, "")
	cluster.remove("_/customresourcedefinitions.apiextensions.k8s.io/certificates.cert-manager.io")
	cluster.remove(stubCoreNamespace + "/certificates.cert-manager.io/console-tls")

	stdout, _, err := pmRun(ctx, pmTestCmd, pmPlanCmd, archiveSampleChart(t, nil),
		"--"+pluginPlanUIHostFlag, stubUIHost, "--"+pluginPlanUIIssuerFlag+"=")
	require.NoError(t, err)
	var plan installPlan
	require.NoError(t, yaml.Unmarshal([]byte(stdout), &plan))
	for check, secret := range map[string]string{checkBackendTLSSecret: sampleBackendTLS, checkUITLSSecret: sampleUITLS} {
		require.Equal(t, planCheck{Name: check, OK: true, Detail: "secrets " + secret}, planCheckNamed(t, plan, check))
	}
	require.True(t, planCheckNamed(t, plan, checkCertManager).OK)
	require.Equal(t, sampleBackend, plan.BackendURL)
	require.Equal(t, "https://"+stubUIHost, plan.UIOrigin)
	require.NotContains(t, strings.Join(cluster.calls(), "\n"), "cert-manager.io")
}

func TestPlanKeepsCertManagerForTheManagedUI(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	cluster.put(stubSecrets+sampleBackendTLS, "")

	plan, _, err := pmPlan(t, ctx, archiveSampleChart(t, nil), "--"+pluginPlanPluginCAIssuerFlag+"=")
	require.NoError(t, err)
	require.True(t, planCheckNamed(t, plan, checkBackendTLSSecret).OK)
	require.True(t, planCheckNamed(t, plan, checkCertManager).OK)
	require.True(t, planCheckNamed(t, plan, checkUIIssuer).OK)
	require.Contains(t, strings.Join(cluster.calls(), "\n"), "get clusterissuers.cert-manager.io "+stubUIIssuer+" -o name")
}

func TestPlanWithAnExternalUIGatewayKeepsTheUIOrigin(t *testing.T) {
	_, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	chart := archiveSampleChart(t, map[string]string{
		pluginChartValuesFile: strings.Replace(sampleChartFiles[pluginChartValuesFile], "gateway:\n      enabled: true", "gateway:\n      enabled: false", 1),
	})
	cluster.remove(stubGateways)
	cluster.remove(stubCoreNamespace + "/certificates.cert-manager.io/console-tls")

	plan, _, err := pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Equal(t, "https://"+stubUIHost, plan.UIOrigin)
	require.NotContains(t, plan.SiteValues["runtime"].(map[string]any)["ui"], "gateway")
	require.NotContains(t, strings.Join(cluster.calls(), "\n"), stubUIIssuer)
}

func TestPlanRecordsFailedChecksAndStillWritesThePlan(t *testing.T) {
	fixture, ctx := newPluginManagerServer(t)
	cluster := newStubCluster(t)
	chart := archiveSampleChart(t, nil)
	missing := map[string]string{
		checkNamespace:        "_/namespaces/" + stubNamespace,
		checkPullSecret:       stubSecrets + samplePullSecret,
		checkGatewayPublicKey: stubSecrets + pluginGatewayPublicKeySecret,
		checkCoreAPICA:        stubSecrets + pluginCoreAPICASecret,
		checkCertManager:      "_/customresourcedefinitions.apiextensions.k8s.io/certificates.cert-manager.io",
		checkCloudNativePG:    "_/customresourcedefinitions.apiextensions.k8s.io/clusters.postgresql.cnpg.io",
		checkPluginCAIssuer:   stubClusterIssuer + stubPluginCA,
		checkUIIssuer:         stubClusterIssuer + stubUIIssuer,
		checkGatewayClass:     "_/gatewayclasses.gateway.networking.k8s.io/" + stubGatewayClass,
	}
	for _, object := range missing {
		cluster.remove(object)
	}
	fixture.hostDisabled = true

	plan, stderr, err := pmPlan(t, ctx, chart)
	require.NoError(t, err)
	for check, object := range missing {
		recorded := planCheckNamed(t, plan, check)
		require.False(t, recorded.OK, check)
		require.Regexp(t, "^"+kubectlInContext+`.* -o name: Error from server \(NotFound\): \S+ "`+filepath.Base(object)+`" not found$`, recorded.Detail)
		require.Contains(t, stderr, "Check "+check+" failed: "+recorded.Detail+"\n")
	}
	require.Equal(t, planCheck{Name: checkPluginManager, Detail: "failed to read the Plugin Manager (plugin_host_disabled): The plugin host is disabled on this Control Plane. Enable the plugin host of this Control Plane first"},
		planCheckNamed(t, plan, checkPluginManager))
	require.Equal(t, planCheck{Name: checkInstallation, Detail: "unknown: the Plugin Manager could not be read"}, planCheckNamed(t, plan, checkInstallation))
	require.Empty(t, plan.Identities.AdmissionCheckerID)
	require.Contains(t, stderr, "The Plugin Manager could not be read, so the plan names no admission checker. 'apply' reuses the one Core records then.\n")
}

func TestPlanLeavesTheAdmissionCheckerEmptyForTheFirstPlugin(t *testing.T) {
	fixture, ctx := newPluginManagerServer(t)
	newStubCluster(t)
	chart := archiveSampleChart(t, nil)

	plan, stderr, err := pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Empty(t, plan.Identities.AdmissionCheckerID)
	require.Contains(t, stderr, "No installation records an admission checker: this is the first plugin of this Core. 'apply' stops before it creates identities, "+
		"so that you can follow the first-plugin procedure for the checker token, unless you pass --create-admission-checker.\n")

	// A purged installation's checker is gone with it.
	pmOtherInstallation(fixture)
	fixture.installations[0].State = cp.PluginInstallationStatePurged
	plan, _, err = pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Empty(t, plan.Identities.AdmissionCheckerID)
}

func TestPlanChecksForAnInstallationItWouldNotContinue(t *testing.T) {
	fixture, ctx := newPluginManagerServer(t)
	newStubCluster(t)
	chart := archiveSampleChart(t, nil)
	origin := "https://" + stubUIHost
	existing := &cp.PluginInstallation{InstallationId: uuid.New(), PluginId: samplePlugin, PackageSha256: samplePackage, State: cp.PluginInstallationStateInstalled,
		BackendUrl: sampleBackend, UiOrigin: &origin, Organizations: []cp.PluginEnablement{}}
	fixture.installations = append(fixture.installations, existing)
	id := existing.InstallationId.String()

	plan, _, err := pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Equal(t, planCheck{Name: checkInstallation, OK: true, Detail: "apply continues installation " + id + " (installed)"}, planCheckNamed(t, plan, checkInstallation))

	existing.BackendUrl = pmTestBackend
	plan, _, err = pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Equal(t, planCheck{Name: checkInstallation, Detail: "installation " + id + " uses backend URL " + pmTestBackend + ", not " + sampleBackend}, planCheckNamed(t, plan, checkInstallation))

	existing.BackendUrl, existing.State = sampleBackend, cp.PluginInstallationStatePurged
	plan, _, err = pmPlan(t, ctx, chart)
	require.NoError(t, err)
	require.Equal(t, planCheck{Name: checkInstallation, OK: true, Detail: "dev.example.sample has no installation"}, planCheckNamed(t, plan, checkInstallation))
	for _, request := range fixture.requestLines() {
		require.True(t, strings.HasPrefix(request, http.MethodGet+" "), request)
	}
}

// TestPlanReadsReleasedPluginCharts holds the contract against real chart
// archives, which are not part of this repository:
//
//	OCTL_TEST_PLUGIN_CHARTS=/path/drift-detection-0.1.2.tgz:/path/other.tgz go test ./internal/command -run TestPlanReadsReleasedPluginCharts
func TestPlanReadsReleasedPluginCharts(t *testing.T) {
	charts := filepath.SplitList(os.Getenv("OCTL_TEST_PLUGIN_CHARTS"))
	if len(charts) == 0 {
		t.Skip("OCTL_TEST_PLUGIN_CHARTS names no chart archives")
	}
	_, ctx := newPluginManagerServer(t)
	for _, chart := range charts {
		cluster := newStubCluster(t)
		plan, _, err := pmPlan(t, ctx, chart)
		require.NoError(t, err, chart)
		cluster.put(stubSecrets+plan.Chart.Name+"-images", "")
		plan, _, err = pmPlan(t, ctx, chart)
		require.NoError(t, err, chart)
		require.Regexp(t, `^[0-9a-f]{64}$`, plan.Plugin.ManifestSHA256)
		require.Equal(t, plan.Chart.Name, plan.Release)
		require.Regexp(t, "^https://"+plan.Chart.Name+`-runtime\.stellwerk-plugins\.svc:\d+$`, plan.BackendURL)
		for _, check := range plan.Checks {
			require.True(t, check.OK, "%s: %s: %s", chart, check.Name, check.Detail)
		}

		cluster.put(stubSecrets+plan.Chart.Name+"-backend-tls", "")
		cluster.put(stubSecrets+plan.Chart.Name+"-ui-tls", "")
		cluster.remove("_/customresourcedefinitions.apiextensions.k8s.io/certificates.cert-manager.io")
		external, _, err := pmPlan(t, ctx, chart, "--"+pluginPlanPluginCAIssuerFlag+"=", "--"+pluginPlanUIIssuerFlag+"=")
		require.NoError(t, err, chart)
		require.True(t, planCheckNamed(t, external, checkBackendTLSSecret).OK, chart)
		require.True(t, planCheckNamed(t, external, checkUITLSSecret).OK, chart)
		require.True(t, planCheckNamed(t, external, checkCertManager).OK, chart)
	}
}
