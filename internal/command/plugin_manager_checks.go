package command

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"github.com/pkg/errors"
	"golang.org/x/mod/semver"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
)

const (
	// The Secrets every plugin chart mounts from its namespace.
	pluginGatewayPublicKeySecret = "plugin-gateway-public-key-v1"
	pluginCoreAPICASecret        = "core-api-ca-v1" // #nosec G101 -- the name of a Secret with a public CA bundle

	checkPluginManager    = "plugin-manager"
	checkRelease          = "release"
	checkNamespace        = "namespace"
	checkPullSecret       = "pull-secret"
	checkGatewayPublicKey = "gateway-public-key"
	checkCoreAPICA        = "core-api-ca"
	checkCertManager      = "cert-manager-crd"
	checkCloudNativePG    = "cloudnative-pg-crd"
	checkPluginCAIssuer   = "plugin-ca-issuer"
	checkBackendTLSSecret = "backend-tls-secret" // #nosec G101 -- preflight check name
	checkUIIssuer         = "ui-issuer"
	checkUITLSSecret      = "ui-tls-secret" // #nosec G101 -- preflight check name
	checkGatewayClass     = "gateway-class"
	checkInstallation     = "installation"
)

// unskippableChecks guard the release, installation and the HTTPS Secrets
// the chart expects the operator to provision before apply writes anything.
var unskippableChecks = []string{checkRelease, checkInstallation, checkBackendTLSSecret, checkUITLSSecret}

type planCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// siteObjects are the cluster objects the site values name. The checks read
// them from the values, so they also hold for what a reviewer edited.
type siteObjects struct {
	BackendTLS struct {
		IssuerRef struct {
			Name string `json:"name"`
		} `json:"issuerRef"`
	} `json:"backendTLS"`
	Runtime struct {
		PluginSecretFiles []pluginSecretMount `json:"pluginSecretFiles"`
		Images            struct {
			PullSecrets []struct {
				Name string `json:"name"`
			} `json:"pullSecrets"`
		} `json:"images"`
		UI struct {
			Gateway pluginUIGateway `json:"gateway"`
		} `json:"ui"`
	} `json:"runtime"`
}

type pluginSecretMount struct {
	Name       string `json:"name"`
	SecretName string `json:"secretName"`
	MountPath  string `json:"mountPath"`
	Items      []struct {
		Key  string `json:"key"`
		Path string `json:"path"`
	} `json:"items"`
}

type pluginUIGateway struct {
	Enabled               bool   `json:"enabled"`
	ClassName             string `json:"className"`
	IssuerName            string `json:"issuerName"`
	CertificateSecretName string `json:"certificateSecretName"`
}

// effectiveSiteValues combines the pinned chart defaults and the values
// Helm will be given. Maps merge recursively, and an override replaces an
// entire list, including runtime.pluginSecretFiles.
func effectiveSiteValues(defaults, overrides map[string]any) map[string]any {
	values := make(map[string]any, len(defaults)+len(overrides))
	maps.Copy(values, defaults)
	for key, override := range overrides {
		defaultMap, defaultIsMap := defaults[key].(map[string]any)
		overrideMap, overrideIsMap := override.(map[string]any)
		if defaultIsMap && overrideIsMap {
			override = effectiveSiteValues(defaultMap, overrideMap)
		}
		values[key] = override
	}
	return values
}

// backendTLSMount finds the one mount that supplies the file names used
// by the backend. An override has to preserve the mount point in the chart.
func backendTLSMount(mounts []pluginSecretMount, mountPath string) pluginSecretMount {
	var found pluginSecretMount
	var seenMountPath bool
	for _, mount := range mounts {
		if mount.MountPath == "" || (mountPath != "" && mount.MountPath != mountPath) {
			continue
		}
		if mountPath != "" {
			if seenMountPath {
				return pluginSecretMount{}
			}
			seenMountPath = true
		}
		var cert, key bool
		for _, item := range mount.Items {
			cert = cert || item.Key == "tls.crt" && item.Path == "tls.crt"
			key = key || item.Key == "tls.key" && item.Path == "tls.key"
		}
		if mount.Name != "" && cert && key {
			if found.MountPath != "" {
				return pluginSecretMount{}
			}
			found = mount
		}
	}
	return found
}

func siteObjectsOf(values map[string]any) (siteObjects, error) {
	var objects siteObjects
	if raw, err := json.Marshal(values); err != nil {
		return siteObjects{}, errors.Wrap(err, "invalid siteValues")
	} else if err := json.Unmarshal(raw, &objects); err != nil {
		return siteObjects{}, errors.Wrap(err, "siteValues do not have the shape of the chart's site values")
	}
	return objects, nil
}

func (o siteObjects) pullSecrets() []string {
	var names []string
	for _, secret := range o.Runtime.Images.PullSecrets {
		names = append(names, secret.Name)
	}
	return names
}

// names are the Secrets and issuers the site values name.
func (o siteObjects) names() []string {
	var names []string
	for _, name := range append(o.pullSecrets(), o.BackendTLS.IssuerRef.Name, o.Runtime.UI.Gateway.IssuerName) {
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

// plannedInstallation finds the installation of the plan's plugin that apply
// continues. An installation the plan does not describe is an error: it
// needs an upgrade or an operator's decision, not an install.
func plannedInstallation(installations []cp.PluginInstallation, plan installPlan) (*cp.PluginInstallation, error) {
	for _, item := range installations {
		if item.PluginId != plan.Plugin.ID || item.State == cp.PluginInstallationStatePurged {
			continue
		}
		if err := resumable(item, plan.Plugin.ManifestSHA256, plan.BackendURL, plan.UIOrigin); err != nil {
			return nil, err
		}
		return &item, nil
	}
	return nil, nil
}

// siteChecks runs the preflight checks of the cluster, which plan and apply
// both run.
func siteChecks(site pluginSite, plan installPlan, chart pluginChart) ([]planCheck, error) {
	objects, err := siteObjectsOf(effectiveSiteValues(chart.siteDefaults, plan.SiteValues))
	if err != nil {
		return nil, err
	}
	// exist checks that every named object exists, in the plugin namespace
	// unless the resource is cluster-wide. Site values may name none.
	exist := func(check, namespace, resource string, names ...string) planCheck {
		var found []string
		for _, name := range names {
			if name == "" {
				continue
			}
			args := []string{"get", resource, name, "-o", "name"}
			if namespace != "" {
				args = append([]string{"-n", namespace}, args...)
			}
			if _, err := site.kubectl(args...); err != nil {
				return planCheck{Name: check, Detail: err.Error()}
			}
			found = append(found, name)
		}
		if len(found) == 0 {
			return planCheck{Name: check, OK: true, Detail: "the site values name none"}
		}
		return planCheck{Name: check, OK: true, Detail: resource + " " + strings.Join(found, ", ")}
	}
	checks := []planCheck{
		exist(checkNamespace, "", "namespaces", plan.Namespace),
		exist(checkPullSecret, plan.Namespace, "secrets", objects.pullSecrets()...),
		exist(checkGatewayPublicKey, plan.Namespace, "secrets", pluginGatewayPublicKeySecret),
		exist(checkCoreAPICA, plan.Namespace, "secrets", pluginCoreAPICASecret),
	}
	const crds = "customresourcedefinitions.apiextensions.k8s.io"
	certManager := planCheck{Name: checkCertManager, OK: true, Detail: "the site values name no certificate issuers"}
	backendIssuer, gateway := objects.BackendTLS.IssuerRef.Name, objects.Runtime.UI.Gateway
	if !chart.hasUI || !gateway.Enabled {
		gateway = pluginUIGateway{}
	}
	if backendIssuer != "" || gateway.IssuerName != "" {
		certManager = exist(checkCertManager, "", crds, "certificates.cert-manager.io")
	}
	checks = append(checks, certManager, exist(checkCloudNativePG, "", crds, "clusters.postgresql.cnpg.io"))
	externalSecret := func(check, name, missing string) planCheck {
		if name == "" {
			return planCheck{Name: check, Detail: missing}
		}
		if !dnsSubdomain.MatchString(name) || len(name) > 253 {
			return planCheck{Name: check, Detail: fmt.Sprintf("TLS Secret %q is not a DNS name", name)}
		}
		return exist(check, plan.Namespace, "secrets", name)
	}
	backend := exist(checkPluginCAIssuer, "", "clusterissuers.cert-manager.io", backendIssuer)
	if backendIssuer == "" {
		defaults, err := siteObjectsOf(chart.siteDefaults)
		if err != nil {
			return nil, err
		}
		mount := backendTLSMount(defaults.Runtime.PluginSecretFiles, "")
		secret := ""
		if mount.MountPath != "" {
			secret = backendTLSMount(objects.Runtime.PluginSecretFiles, mount.MountPath).SecretName
		}
		backend = externalSecret(checkBackendTLSSecret, secret,
			"without a backend issuer, runtime.pluginSecretFiles must mount one Secret with tls.crt and tls.key at the chart's backend TLS mount path")
	}
	ui := exist(checkUIIssuer, "", "clusterissuers.cert-manager.io", gateway.IssuerName)
	if gateway.Enabled && gateway.IssuerName == "" {
		ui = externalSecret(checkUITLSSecret, gateway.CertificateSecretName,
			"without a UI issuer, runtime.ui.gateway.certificateSecretName must name the UI TLS Secret")
	}
	return append(checks,
		backend,
		ui,
		exist(checkGatewayClass, "", "gatewayclasses.gateway.networking.k8s.io", gateway.ClassName),
		releaseCheck(site, plan),
	), nil
}

func pluginManagerCheck(unreadable error) planCheck {
	if unreadable != nil {
		return planCheck{Name: checkPluginManager, Detail: unreadable.Error()}
	}
	return planCheck{Name: checkPluginManager, OK: true, Detail: "the Plugin Manager answers and the plugin host is on"}
}

// releaseCheck refuses a Helm release of another chart under the plan's
// release name, since upgrading it to the plugin chart would delete what it
// runs, and a release a Helm operation still holds.
func releaseCheck(site pluginSite, plan installPlan) planCheck {
	release, err := site.release(plan.Namespace, plan.Release)
	switch {
	case err != nil:
		return planCheck{Name: checkRelease, Detail: err.Error()}
	case release == nil:
		return planCheck{Name: checkRelease, OK: true, Detail: fmt.Sprintf("namespace %s has no release %s", plan.Namespace, plan.Release)}
	}
	version, ours := strings.CutPrefix(release.Chart, plan.Chart.Name+"-")
	if !ours || !semver.IsValid("v"+strings.TrimPrefix(version, "v")) {
		return planCheck{Name: checkRelease, Detail: fmt.Sprintf("release %s in namespace %s runs chart %s, not %s: plan again with another --%s", plan.Release, plan.Namespace, release.Chart, plan.Chart.Name, pluginPlanReleaseFlag)}
	}
	var recovery string
	switch release.Status {
	case "pending-install":
		recovery = "inspect 'helm status' and 'helm history'. If the install was interrupted and has no good revision, review its resources and use 'helm uninstall' before retrying"
	case "pending-upgrade", "pending-rollback":
		recovery = "inspect 'helm status' and 'helm history'. If the operation was interrupted, use 'helm rollback' with a known good revision before retrying"
	case "uninstalling":
		recovery = "inspect 'helm status'. If the uninstall was interrupted, finish it before retrying"
	default:
		if !strings.HasPrefix(release.Status, "pending-") {
			return planCheck{Name: checkRelease, OK: true, Detail: fmt.Sprintf("release %s runs %s (%s)", plan.Release, release.Chart, release.Status)}
		}
		recovery = "inspect 'helm status' and finish the interrupted operation before retrying"
	}
	return planCheck{Name: checkRelease, Detail: fmt.Sprintf("release %s is %s: wait if the Helm operation is still running, or %s", plan.Release, release.Status, recovery)}
}

// installationCheck reports what plannedInstallation found for the plugin.
func installationCheck(pluginID string, existing *cp.PluginInstallation, refusal error) planCheck {
	switch {
	case refusal != nil:
		return planCheck{Name: checkInstallation, Detail: refusal.Error()}
	case existing != nil:
		return planCheck{Name: checkInstallation, OK: true, Detail: fmt.Sprintf("apply continues installation %s (%s)", existing.InstallationId, existing.State)}
	}
	return planCheck{Name: checkInstallation, OK: true, Detail: fmt.Sprintf("%s has no installation", pluginID)}
}
