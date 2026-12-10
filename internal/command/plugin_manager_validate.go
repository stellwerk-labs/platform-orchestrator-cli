package command

import (
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/pkg/errors"
)

// The longest name the runtime chart derives from the release is the
// migration Job's, <release>-runtime-migration, and Kubernetes allows 63.
const pluginReleaseNameLimit = 63 - len("-"+pluginChartRuntimeAlias+"-migration")

var (
	// A release names the plugin's Service, so it must be a DNS-1035 label.
	pluginReleaseName = regexp.MustCompile(`^[a-z]([-a-z0-9]*[a-z0-9])?$`)
	dnsLabel          = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	dnsSubdomain      = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
)

// pluginOwnedValues are the values site values must leave alone: apply sets
// the first two itself, and plan derives the backend URL, the workload, the
// ServiceAccount and the identity of the package from the others.
var pluginOwnedValues = []string{
	"runtime.installationId", "runtime.migration.enabled",
	"runtime.nameOverride", "runtime.serviceAccount.create", "runtime.serviceAccount.name",
	"runtime.plugin", "runtime.package.manifestSHA256", "runtime.workloadIdentity.audience", "runtime.ui.enabled",
}

// pluginWorkloadName is the name the runtime chart gives the plugin's
// workload, Service and ServiceAccount.
func pluginWorkloadName(release string) string { return release + "-" + pluginChartRuntimeAlias }

func pluginBackendURL(release, namespace string, port int) string {
	return fmt.Sprintf("https://%s.%s.svc:%d", pluginWorkloadName(release), namespace, port)
}

// validate refuses a plan that apply could not carry out as it is written:
// names Kubernetes or Helm would refuse only after Core holds the
// installation, fields that no longer derive from the chart, the release and
// the namespace, and site values that set what apply owns. plan runs it
// before it writes the plan, apply after it read it; both have loaded the
// chart, which refuses a reference plan would not record.
func (p installPlan) validate(chart pluginChart) error {
	var violations []string
	require := func(holds bool, violation string, args ...any) {
		if !holds {
			violations = append(violations, fmt.Sprintf(violation, args...))
		}
	}
	require(pluginReleaseName.MatchString(p.Release) && len(p.Release) <= pluginReleaseNameLimit,
		"release %q is not a DNS label of at most %d characters that starts with a letter, which %s needs (--%s)", p.Release, pluginReleaseNameLimit, pluginWorkloadName("<release>")+"-migration", pluginPlanReleaseFlag)
	require(dnsLabel.MatchString(p.Namespace), "namespace %q is not a DNS label", p.Namespace)
	if p.Identities.AdmissionCheckerID != "" {
		_, err := uuid.Parse(p.Identities.AdmissionCheckerID)
		require(err == nil, "identities.admissionCheckerId %q is not a UUID", p.Identities.AdmissionCheckerID)
	}
	objects, err := siteObjectsOf(p.SiteValues)
	if err != nil {
		return err
	}
	for _, name := range objects.names() {
		require(dnsSubdomain.MatchString(name) && len(name) <= 253, "siteValues name the Secret or issuer %q, which is not a DNS name", name)
	}
	require(p.Chart.Name == chart.name && p.Chart.Version == chart.version && p.Plugin == chart.plannedPlugin() &&
		reflect.DeepEqual(p.LicenceTrust, planLicenceTrustOf(chart.licenceTrust)) && p.Identities.Audience == chart.audience,
		"chart, plugin, licenceTrust or identities.audience is not what the chart says")
	require(p.BackendURL == pluginBackendURL(p.Release, p.Namespace, chart.port) && p.Identities.ServiceAccount == pluginWorkloadName(p.Release),
		"backendUrl or identities.serviceAccount does not derive from release and namespace: plan again instead of editing release or namespace")
	for _, key := range pluginOwnedValues {
		require(!hasValue(p.SiteValues, strings.Split(key, ".")), "siteValues set %s, which apply owns", key)
	}
	if len(violations) > 0 {
		return errors.Errorf("the plan is invalid: %s", strings.Join(violations, "; "))
	}
	return nil
}

// hasValue says whether the values set the key at path.
func hasValue(values map[string]any, path []string) bool {
	value, ok := values[path[0]]
	if !ok || len(path) == 1 {
		return ok
	}
	nested, isMap := value.(map[string]any)
	return isMap && hasValue(nested, path[1:])
}
