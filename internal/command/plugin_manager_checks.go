package command

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pkg/errors"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
)

const (
	// The Secrets every plugin chart mounts from its namespace.
	pluginGatewayPublicKeySecret = "plugin-gateway-public-key-v1"
	pluginCoreAPICASecret        = "core-api-ca-v1" // #nosec G101 -- the name of a Secret with a public CA bundle

	checkPluginManager    = "plugin-manager"
	checkChart            = "chart"
	checkNamespace        = "namespace"
	checkPullSecret       = "pull-secret"
	checkGatewayPublicKey = "gateway-public-key"
	checkCoreAPICA        = "core-api-ca"
	checkCertManager      = "cert-manager-crd"
	checkCloudNativePG    = "cloudnative-pg-crd"
	checkPluginCAIssuer   = "plugin-ca-issuer"
	checkUIIssuer         = "ui-issuer"
	checkGatewayClass     = "gateway-class"
	checkInstallation     = "installation"
)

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
		Images struct {
			PullSecrets []struct {
				Name string `json:"name"`
			} `json:"pullSecrets"`
		} `json:"images"`
		UI struct {
			Gateway struct {
				ClassName  string `json:"className"`
				IssuerName string `json:"issuerName"`
			} `json:"gateway"`
		} `json:"ui"`
	} `json:"runtime"`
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

// installChecks runs the preflight checks of a plan. unreadable is why the
// Plugin Manager could not be read, if it could not.
func installChecks(site pluginSite, plan installPlan, chart pluginChart, installations []cp.PluginInstallation, unreadable error) ([]planCheck, error) {
	var objects siteObjects
	if raw, err := json.Marshal(plan.SiteValues); err != nil {
		return nil, errors.Wrap(err, "invalid siteValues")
	} else if err := json.Unmarshal(raw, &objects); err != nil {
		return nil, errors.Wrap(err, "siteValues do not have the shape of the chart's site values")
	}
	var pullSecrets []string
	for _, secret := range objects.Runtime.Images.PullSecrets {
		pullSecrets = append(pullSecrets, secret.Name)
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
	const crds = "customresourcedefinitions.apiextensions.k8s.io"
	return []planCheck{
		pluginManagerCheck(unreadable),
		chartCheck(plan, chart),
		exist(checkNamespace, "", "namespaces", plan.Namespace),
		exist(checkPullSecret, plan.Namespace, "secrets", pullSecrets...),
		exist(checkGatewayPublicKey, plan.Namespace, "secrets", pluginGatewayPublicKeySecret),
		exist(checkCoreAPICA, plan.Namespace, "secrets", pluginCoreAPICASecret),
		exist(checkCertManager, "", crds, "certificates.cert-manager.io"),
		exist(checkCloudNativePG, "", crds, "clusters.postgresql.cnpg.io"),
		exist(checkPluginCAIssuer, "", "clusterissuers.cert-manager.io", objects.BackendTLS.IssuerRef.Name),
		exist(checkUIIssuer, "", "clusterissuers.cert-manager.io", objects.Runtime.UI.Gateway.IssuerName),
		exist(checkGatewayClass, "", "gatewayclasses.gateway.networking.k8s.io", objects.Runtime.UI.Gateway.ClassName),
		installationCheck(plan, installations, unreadable),
	}, nil
}

func pluginManagerCheck(unreadable error) planCheck {
	if unreadable != nil {
		return planCheck{Name: checkPluginManager, Detail: unreadable.Error()}
	}
	return planCheck{Name: checkPluginManager, OK: true, Detail: "the Plugin Manager answers and the plugin host is on"}
}

// chartCheck holds the chart against the plan: a local chart can change
// after the plan was written.
func chartCheck(plan installPlan, chart pluginChart) planCheck {
	if plan.Chart.Name != chart.name || plan.Chart.Version != chart.version || plan.Plugin != chart.plannedPlugin() {
		pluginManifest := "no plugin manifest"
		if chart.pluginManifest != nil {
			pluginManifest = "its plugin manifest"
		}
		return planCheck{Name: checkChart, Detail: fmt.Sprintf("%s is now %s %s with package %s and %s, not what the plan was written for; plan again",
			plan.Chart.Reference, chart.name, chart.version, chart.manifestSHA256, pluginManifest)}
	}
	return planCheck{Name: checkChart, OK: true, Detail: fmt.Sprintf("%s %s follows the plugin chart contract", chart.name, chart.version)}
}

func installationCheck(plan installPlan, installations []cp.PluginInstallation, unreadable error) planCheck {
	if unreadable != nil {
		return planCheck{Name: checkInstallation, Detail: "unknown: the Plugin Manager could not be read"}
	}
	existing, err := plannedInstallation(installations, plan)
	switch {
	case err != nil:
		return planCheck{Name: checkInstallation, Detail: err.Error()}
	case existing != nil:
		return planCheck{Name: checkInstallation, OK: true, Detail: fmt.Sprintf("apply continues installation %s (%s)", existing.InstallationId, existing.State)}
	}
	return planCheck{Name: checkInstallation, OK: true, Detail: fmt.Sprintf("%s has no installation", plan.Plugin.ID)}
}
