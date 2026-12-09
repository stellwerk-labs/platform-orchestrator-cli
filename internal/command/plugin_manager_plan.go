package command

import (
	"cmp"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pkg/errors"
	"github.com/spf13/cobra"

	cp "github.com/stellwerk-labs/platform-orchestrator-cli/clients/platform-orchestrator-cp"
)

const (
	pluginPlanOutFlag            = "plan-out"
	pluginPlanKubeContextFlag    = "kube-context"
	pluginPlanCoreNamespaceFlag  = "core-namespace"
	pluginPlanNamespaceFlag      = "namespace"
	pluginPlanReleaseFlag        = "release"
	pluginPlanUIHostFlag         = "ui-host"
	pluginPlanPullSecretFlag     = "pull-secret"
	pluginPlanPluginCAIssuerFlag = "plugin-ca-issuer"
	pluginPlanConsoleOriginFlag  = "console-origin"
	pluginPlanGatewayClassFlag   = "gateway-class"
	pluginPlanUIIssuerFlag       = "ui-issuer"

	installPlanSchemaVersion = 1

	// What the Core chart names its Console origin and its Console Gateway.
	coreConsoleOriginKey      = "UI_HOST_URL"
	coreFrontendGatewaySuffix = "-frontend-gateway"
)

// installPlan is the file 'plan' writes, a human reviews and 'apply'
// executes. It holds everything apply needs and nothing secret.
type installPlan struct {
	SchemaVersion int            `json:"schemaVersion"`
	CoreAPIURL    string         `json:"coreApiUrl"`
	KubeContext   string         `json:"kubeContext"`
	ClusterUID    string         `json:"clusterUid"` // of kube-system: a context name can stand for another cluster
	Chart         planChart      `json:"chart"`
	Plugin        planPlugin     `json:"plugin"`
	Release       string         `json:"release"`
	Namespace     string         `json:"namespace"`
	BackendURL    string         `json:"backendUrl"`
	UIOrigin      string         `json:"uiOrigin,omitempty"`
	Identities    planIdentities `json:"identities"`
	// LicenceTrust shows, for review, the licence trust the plugin manifest
	// brings. apply registers the plugin manifest plugin.manifestSHA256
	// names, never this summary.
	LicenceTrust planLicenceTrust `json:"licenceTrust"`
	// SiteValues are the Helm values of this site, without the installation
	// UUID Core has yet to assign. They are the reviewer's to edit: apply
	// passes on keys it does not know.
	SiteValues map[string]any `json:"siteValues"`
	// Checks are the preflight results when the plan was written. apply runs
	// them again and decides on the fresh results.
	Checks []planCheck `json:"checks"`
}

type planChart struct {
	Reference string `json:"reference"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	// SHA256 is the SHA-256 of the chart archive: apply deploys these bytes
	// and no other.
	SHA256 string `json:"sha256"`
}

type planPlugin struct {
	ID             string `json:"id"`
	Version        string `json:"version"`
	ManifestSHA256 string `json:"manifestSHA256"`
	// HasPluginManifest says whether the chart ships the plugin manifest,
	// the file whose SHA-256 is ManifestSHA256. apply then registers the
	// package with it: the digest pins exactly the reviewed file.
	HasPluginManifest bool `json:"hasPluginManifest"`
}

// planLicenceTrust is what the reviewer needs to know about the licence
// trust of the plugin. Core verifies it; the plan only shows it.
type planLicenceTrust struct {
	// Source is where Core takes the trust from once the installation is
	// active, named as Core's installation read names it: package when the
	// plugin manifest brings licence trust, else operator_file, Core's trust
	// file.
	Source     cp.PluginInstallationEntitlementTrustSource `json:"source"`
	TrustClass string                                      `json:"trustClass,omitempty"`
	Issuers    []planTrustIssuer                           `json:"issuers,omitempty"`
}

type planTrustIssuer struct {
	ID        string         `json:"id"`
	PluginIDs []string       `json:"pluginIds"`
	Keys      []planTrustKey `json:"keys"`
}

type planTrustKey struct {
	KID string `json:"kid"`
	// PublicKeySHA256 is the SHA-256 of the public key in DER, to compare
	// with the fingerprint the publisher announced.
	PublicKeySHA256 string `json:"publicKeySHA256"`
	ValidFrom       string `json:"validFrom"`
	// ValidUntil is empty for a key without end.
	ValidUntil string `json:"validUntil,omitempty"`
}

type planIdentities struct {
	WorkloadIssuer string `json:"workloadIssuer"`
	ServiceAccount string `json:"serviceAccount"`
	Audience       string `json:"audience"`
	// AdmissionCheckerID is empty when no installation of this Core records
	// a checker to reuse: the first plugin.
	AdmissionCheckerID string `json:"admissionCheckerId"`
}

var PlanPluginInstallation = &cobra.Command{
	Use:   "plan <chart>",
	Args:  cobra.ExactArgs(1),
	Short: "Propose the installation of a plugin chart as a plan file to review; changes nothing",
	Long: `Propose the installation of a plugin chart as a plan to review and hand to 'apply'.

<chart> is an OCI reference pinned by digest (oci://...@sha256:...) or a chart archive (.tgz), not a chart directory:
the plan records the SHA-256 of the archive, and 'apply' deploys exactly those bytes. The chart must follow the plugin
chart contract: its name is the default release name, its runtime dependency has the alias "runtime", values.yaml
sets runtime.plugin.id, .version and .port, runtime.package.manifestSHA256, runtime.workloadIdentity.audience and
runtime.ui.enabled, and the registration manifest is files/registration-manifest.json, with runtime.plugin.id and
.version as its id and version.

A chart may ship the package's plugin manifest as files/plugin-manifest.json: its SHA-256 must then be
runtime.package.manifestSHA256 and it must name runtime.plugin.id and .version. The plan records that 'apply' registers
the package with it, and shows the licence trust it brings (entitlement.trust) under licenceTrust for review: per
issuer the plugins it names and its keys, each with its ID, its validity and the SHA-256 of its public key in DER,
which 'openssl pkey -pubin -outform DER | sha256sum' prints, to compare with what the publisher announced. Core, not
octl, verifies that trust and uses it instead of its operator trust file once the installation is active. Charts of
older plugin versions ship no plugin manifest: the package then brings no licence trust (licenceTrust.source
operator_file) and the operator trust file applies.

The plan takes the plugin from the chart, the Core API URL from the octl configuration and the site from the cluster.
kubectl reads the cluster, always in --` + pluginPlanKubeContextFlag + `: the ServiceAccount token issuer and, from Core's objects in
--` + pluginPlanCoreNamespaceFlag + `, the Console origin, the GatewayClass and the issuer of the Console certificate. A flag overrides
each of them; what cannot be discovered needs its flag. helm only pulls an OCI reference.

Omit --` + pluginPlanPluginCAIssuerFlag + ` to use the chart's existing backend TLS Secret. Its certificate must cover
the backend Service name and be issued by the plugin CA Core trusts. Set --` + pluginPlanUIIssuerFlag + `= to use
the UI Gateway's existing TLS Secret for the UI host. Provision both in the plugin namespace before applying.

The admission checker is the one an installation of this Core already records. Without one this is the first plugin
of the Core: the checker is left empty and 'apply' stops before it creates identities.

Preflight checks are recorded with the plan, passed or failed:
` + checkPluginManager + `, ` + checkNamespace + `, ` + checkPullSecret + `, ` + checkGatewayPublicKey + `, ` + checkCoreAPICA + `, ` + checkCertManager + `, ` + checkCloudNativePG + `,
` + checkPluginCAIssuer + ` or ` + checkBackendTLSSecret + `, ` + checkUIIssuer + ` or ` + checkUITLSSecret + `, ` + checkGatewayClass + `, ` + checkRelease + ` (no release of another chart has the release name) and
` + checkInstallation + `. A failed check does not stop the plan: fix it and apply, which runs the checks again.

Nothing in Core or in the cluster changes, and the plan contains no secret. Edit its siteValues before
applying, for example to add runtime.hostAliases: 'apply' passes them to Helm as they are and only adds the
installation UUID. They may not set what apply sets or the plan derives from the chart ('apply --help' lists it), and
release, namespace and the fields derived from the chart are not to be edited: plan again instead. The plan is
validated before it is written, and 'apply' refuses a plan that fails the same validation.`,
	Example: `  # Plan the installation of a chart from the registry and review it.
  octl plugin-manager plan oci://registry.example.com/charts/drift-detection@sha256:<digest> \
    --ui-host drift.plugins.example.com --plugin-ca-issuer plugin-ca --plan-out drift-plan.yaml

  # Plan from a chart archive for another cluster and release name.
  octl plugin-manager plan ./drift-detection-0.1.2.tgz --kube-context staging --release drift \
    --ui-host drift.plugins.example.com --plugin-ca-issuer plugin-ca`,
	RunE: func(cmd *cobra.Command, args []string) error {
		cmd.SilenceUsage = true
		reference, err := pluginChartReference(args[0])
		if err != nil {
			return err
		}
		chart, err := loadPluginChart(cmd.Context(), reference)
		if err != nil {
			return err
		}
		kubeContext, _ := cmd.Flags().GetString(pluginPlanKubeContextFlag)
		if kubeContext == "" {
			current, err := toolOutput(cmd.Context(), "kubectl", "config", "current-context")
			if err != nil {
				return errors.Wrapf(err, "cannot tell the current kube context; name one with --%s", pluginPlanKubeContextFlag)
			}
			kubeContext = strings.TrimSpace(current)
		}
		site := pluginSite{ctx: cmd.Context(), kubeContext: kubeContext}
		plan, err := newInstallPlan(cmd, site, reference, chart)
		if err != nil {
			return err
		}
		if err := plan.validate(chart); err != nil {
			return err
		}

		w, unreadable := newPluginManagerWriter(cmd)
		var installations []cp.PluginInstallation
		if unreadable == nil {
			installations = w.installations
			plan.Identities.AdmissionCheckerID = recordedAdmissionChecker(installations)
		}
		if plan.Checks, err = planChecks(site, plan, chart, installations, unreadable); err != nil {
			return err
		}
		if err := writeInstallPlan(cmd, plan); err != nil {
			return err
		}
		if plan.LicenceTrust.Source == cp.PluginInstallationEntitlementTrustSourcePackage {
			infoMessageF("The package brings licence trust: review licenceTrust in the plan. Once the installation is active, Core verifies the plugin's licences " +
				"against it instead of its operator trust file: import them after 'apply'.")
		} else {
			infoMessageF("The package brings no licence trust: Core verifies the plugin's licences against its operator trust file.")
		}
		for _, check := range plan.Checks {
			if !check.OK {
				changedMessageF("Check %s failed: %s", check.Name, check.Detail)
			}
		}
		switch {
		case unreadable != nil:
			changedMessageF("The Plugin Manager could not be read, so the plan names no admission checker. 'apply' reuses the one Core records then.")
		case plan.Identities.AdmissionCheckerID == "":
			changedMessageF("No installation records an admission checker: this is the first plugin of this Core. 'apply' stops before it creates identities, " +
				"so that you can follow the first-plugin procedure for the checker token, unless you pass --" + pluginApplyCreateCheckerFlag + ".")
		}
		return nil
	},
}

// planChecks are the checks plan records: whether the Plugin Manager
// answers, the site checks and what apply would do with the installation.
// unreadable is why the Plugin Manager could not be read, if it could not.
func planChecks(site pluginSite, plan installPlan, chart pluginChart, installations []cp.PluginInstallation, unreadable error) ([]planCheck, error) {
	checks, err := siteChecks(site, plan, chart)
	if err != nil {
		return nil, err
	}
	installation := planCheck{Name: checkInstallation, Detail: "unknown: the Plugin Manager could not be read"}
	if unreadable == nil {
		existing, refusal := plannedInstallation(installations, plan)
		installation = installationCheck(plan.Plugin.ID, existing, refusal)
	}
	return append(append([]planCheck{pluginManagerCheck(unreadable)}, checks...), installation), nil
}

// flagOrDiscovered returns a site value: the flag's when it is set, else
// what the cluster says. What cannot be discovered names the flag to set.
func flagOrDiscovered(cmd *cobra.Command, name, what string, discover func() (string, error)) (string, error) {
	if v, _ := cmd.Flags().GetString(name); v != "" {
		return v, nil
	}
	v, err := discover()
	return v, errors.Wrapf(err, "cannot discover %s; name it with --%s", what, name)
}

// newInstallPlan describes the installation from the chart, the flags and
// what the cluster says where a flag is not set.
func newInstallPlan(cmd *cobra.Command, site pluginSite, reference string, chart pluginChart) (installPlan, error) {
	flag := func(name string) string { v, _ := cmd.Flags().GetString(name); return v }
	release, namespace := cmp.Or(flag(pluginPlanReleaseFlag), chart.name), flag(pluginPlanNamespaceFlag)
	plan := installPlan{
		SchemaVersion: installPlanSchemaVersion, CoreAPIURL: MustConfiguration(cmd.Context()).ApiUrl, KubeContext: site.kubeContext,
		Chart:   planChart{Reference: reference, Name: chart.name, Version: chart.version, SHA256: chart.archiveSHA256},
		Plugin:  chart.plannedPlugin(),
		Release: release, Namespace: namespace,
		BackendURL:   pluginBackendURL(release, namespace, chart.port),
		Identities:   planIdentities{ServiceAccount: pluginWorkloadName(release), Audience: chart.audience},
		LicenceTrust: planLicenceTrustOf(chart.licenceTrust),
	}
	var err error
	if plan.ClusterUID, err = site.clusterUID(); err != nil {
		return installPlan{}, err
	}
	if plan.Identities.WorkloadIssuer, err = flagOrDiscovered(cmd, pluginManagerWorkloadIssuerFlag, "the ServiceAccount token issuer", site.serviceAccountIssuer); err != nil {
		return installPlan{}, err
	}
	runtime := map[string]any{
		"images":           map[string]any{"pullSecrets": []any{map[string]any{"name": cmp.Or(flag(pluginPlanPullSecretFlag), chart.name+"-images")}}},
		"workloadIdentity": map[string]any{"gateway": map[string]any{"url": plan.CoreAPIURL}},
	}
	if chart.hasUI {
		host := flag(pluginPlanUIHostFlag)
		if host == "" {
			return installPlan{}, errors.Errorf("chart %s serves a UI: name its host with --%s", chart.name, pluginPlanUIHostFlag)
		}
		plan.UIOrigin = "https://" + host
		if runtime["ui"], err = uiSiteValues(cmd, site, host, chart.hasUIGateway); err != nil {
			return installPlan{}, err
		}
	}
	plan.SiteValues = map[string]any{
		"backendTLS": map[string]any{"issuerRef": map[string]any{"name": flag(pluginPlanPluginCAIssuerFlag)}},
		"runtime":    runtime,
	}
	return plan, nil
}

// plannedPlugin is what the plan records about the chart's plugin.
func (c pluginChart) plannedPlugin() planPlugin {
	return planPlugin{ID: c.pluginID, Version: c.pluginVersion, ManifestSHA256: c.manifestSHA256, HasPluginManifest: c.pluginManifest != nil}
}

// planLicenceTrustOf shows the licence trust a plugin manifest brings: per
// issuer the plugins it names and its key IDs with their validity window.
func planLicenceTrustOf(trust *licenceTrustDocument) planLicenceTrust {
	if trust == nil {
		return planLicenceTrust{Source: cp.PluginInstallationEntitlementTrustSourceOperatorFile}
	}
	shown := planLicenceTrust{Source: cp.PluginInstallationEntitlementTrustSourcePackage, TrustClass: trust.TrustClass}
	at := func(seconds int64) string { return time.Unix(seconds, 0).UTC().Format(time.RFC3339) }
	for _, issuer := range trust.Issuers {
		keys := []planTrustKey{}
		for _, key := range issuer.Keys {
			shownKey := planTrustKey{KID: key.KID, PublicKeySHA256: key.publicKeySHA256, ValidFrom: at(key.ValidFrom)}
			if key.ValidUntil != 0 {
				shownKey.ValidUntil = at(key.ValidUntil)
			}
			keys = append(keys, shownKey)
		}
		shown.Issuers = append(shown.Issuers, planTrustIssuer{ID: issuer.ID, PluginIDs: issuer.PluginIDs, Keys: keys})
	}
	return shown
}

// uiSiteValues are the site values of the plugin UI. It is served like
// Core's Console: same origin to embed it, same GatewayClass, same issuer.
func uiSiteValues(cmd *cobra.Command, site pluginSite, host string, hasGateway bool) (map[string]any, error) {
	coreNamespace, _ := cmd.Flags().GetString(pluginPlanCoreNamespaceFlag)
	consoleOrigin, err := flagOrDiscovered(cmd, pluginPlanConsoleOriginFlag, "the Console origin", func() (string, error) { return site.consoleOrigin(coreNamespace) })
	if err != nil {
		return nil, err
	}
	if !hasGateway {
		return map[string]any{"consoleOrigin": consoleOrigin}, nil
	}
	consoleGateway := sync.OnceValues(func() (coreConsoleGateway, error) { return site.consoleGateway(coreNamespace) })
	gatewayClass, err := flagOrDiscovered(cmd, pluginPlanGatewayClassFlag, "the GatewayClass", func() (string, error) {
		gateway, err := consoleGateway()
		return gateway.className, err
	})
	if err != nil {
		return nil, err
	}
	uiIssuer, _ := cmd.Flags().GetString(pluginPlanUIIssuerFlag)
	if !cmd.Flags().Changed(pluginPlanUIIssuerFlag) {
		uiIssuer, err = flagOrDiscovered(cmd, pluginPlanUIIssuerFlag, "the issuer of the UI certificate", func() (string, error) {
			gateway, err := consoleGateway()
			if err != nil {
				return "", err
			}
			return site.clusterIssuerOf(coreNamespace, gateway.certificate)
		})
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"consoleOrigin": consoleOrigin,
		"gateway":       map[string]any{"className": gatewayClass, "hostname": host, "issuerName": uiIssuer},
	}, nil
}

// clusterUID reads the identity of the cluster: the UID of its kube-system
// namespace, which no kubeconfig names.
func (c pluginSite) clusterUID() (string, error) {
	var namespace struct {
		Metadata struct {
			UID string `json:"uid"`
		} `json:"metadata"`
	}
	if err := c.kubectlJSON(&namespace, "get", "namespaces", "kube-system"); err != nil {
		return "", errors.Wrapf(err, "cannot read the identity of the cluster of kube context %s", c.kubeContext)
	}
	if namespace.Metadata.UID == "" {
		return "", errors.Errorf("the kube-system namespace of kube context %s has no UID", c.kubeContext)
	}
	return namespace.Metadata.UID, nil
}

// serviceAccountIssuer reads the issuer of the cluster's ServiceAccount
// tokens, which IAM must be configured with to accept the plugin workload.
func (c pluginSite) serviceAccountIssuer() (string, error) {
	out, err := c.kubectl("get", "--raw", "/.well-known/openid-configuration")
	if err != nil {
		return "", err
	}
	var discovery struct {
		Issuer string `json:"issuer"`
	}
	if err := json.Unmarshal([]byte(out), &discovery); err != nil || discovery.Issuer == "" {
		return "", errors.New("the cluster's OpenID configuration names no issuer")
	}
	return discovery.Issuer, nil
}

// consoleOrigin reads the Console origin Core itself is configured with.
func (c pluginSite) consoleOrigin(coreNamespace string) (string, error) {
	var configMaps struct {
		Items []struct {
			Data map[string]string `json:"data"`
		} `json:"items"`
	}
	if err := c.kubectlJSON(&configMaps, "-n", coreNamespace, "get", "configmaps"); err != nil {
		return "", err
	}
	var origins []string
	for _, configMap := range configMaps.Items {
		if origin := strings.TrimSuffix(configMap.Data[coreConsoleOriginKey], "/"); origin != "" && !slices.Contains(origins, origin) {
			origins = append(origins, origin)
		}
	}
	switch len(origins) {
	case 1:
		return origins[0], nil
	case 0:
		return "", errors.Errorf("no ConfigMap in namespace %s has the key %s", coreNamespace, coreConsoleOriginKey)
	}
	return "", errors.Errorf("the ConfigMaps in namespace %s disagree on %s: %s", coreNamespace, coreConsoleOriginKey, strings.Join(origins, ", "))
}

// coreConsoleGateway is what the Gateway of Core's Console tells about the
// site: the plugin UI is served the same way.
type coreConsoleGateway struct {
	className, certificate string
}

func (c pluginSite) consoleGateway(coreNamespace string) (coreConsoleGateway, error) {
	var gateways struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Spec struct {
				GatewayClassName string `json:"gatewayClassName"`
				Listeners        []struct {
					TLS struct {
						CertificateRefs []struct {
							Name string `json:"name"`
						} `json:"certificateRefs"`
					} `json:"tls"`
				} `json:"listeners"`
			} `json:"spec"`
		} `json:"items"`
	}
	if err := c.kubectlJSON(&gateways, "-n", coreNamespace, "get", "gateways.gateway.networking.k8s.io"); err != nil {
		return coreConsoleGateway{}, err
	}
	var found []coreConsoleGateway
	for _, gateway := range gateways.Items {
		if !strings.HasSuffix(gateway.Metadata.Name, coreFrontendGatewaySuffix) {
			continue
		}
		console := coreConsoleGateway{className: gateway.Spec.GatewayClassName}
		for _, listener := range gateway.Spec.Listeners {
			if refs := listener.TLS.CertificateRefs; len(refs) > 0 {
				console.certificate = refs[0].Name
			}
		}
		found = append(found, console)
	}
	if len(found) != 1 || found[0].className == "" {
		return coreConsoleGateway{}, errors.Errorf("namespace %s has %d Gateways named *%s with a class, expected one", coreNamespace, len(found), coreFrontendGatewaySuffix)
	}
	return found[0], nil
}

// clusterIssuerOf reads who issues a certificate of Core. Only a
// ClusterIssuer can also issue in the plugin namespace.
func (c pluginSite) clusterIssuerOf(coreNamespace, certificate string) (string, error) {
	if certificate == "" {
		return "", errors.New("the Console Gateway terminates TLS without a certificate reference")
	}
	var found struct {
		Spec struct {
			IssuerRef struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
			} `json:"issuerRef"`
		} `json:"spec"`
	}
	if err := c.kubectlJSON(&found, "-n", coreNamespace, "get", "certificates.cert-manager.io", certificate); err != nil {
		return "", err
	}
	if issuer := found.Spec.IssuerRef; issuer.Kind != "ClusterIssuer" || issuer.Name == "" {
		return "", errors.Errorf("certificate %s is issued by %s %q, not by a ClusterIssuer the plugin namespace can use", certificate, issuer.Kind, issuer.Name)
	}
	return found.Spec.IssuerRef.Name, nil
}

// recordedAdmissionChecker returns the admission checker an installation of
// this Core records. One checker serves every plugin: its token is already
// configured in the Data Plane.
func recordedAdmissionChecker(installations []cp.PluginInstallation) string {
	for _, item := range installations {
		if item.State != cp.PluginInstallationStatePurged && item.AdmissionCheckerId != nil {
			return item.AdmissionCheckerId.String()
		}
	}
	return ""
}

// writeInstallPlan prints the plan, or stores it for the operator alone.
func writeInstallPlan(cmd *cobra.Command, plan installPlan) error {
	path, _ := cmd.Flags().GetString(pluginPlanOutFlag)
	if path == "" {
		return writePluginManagerResult(cmd, plan)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600) //nolint:gosec // G304: the file the operator named
	if err != nil {
		return errors.Wrap(err, "failed to write the plan")
	}
	// The mode of a file that already exists is kept by the open.
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return errors.Wrap(err, "failed to write the plan")
	}
	if err := MustPrinter(cmd.Context()).Write(file, plan); err != nil {
		_ = file.Close()
		return errors.Wrap(err, "failed to write the plan")
	}
	if err := file.Close(); err != nil {
		return errors.Wrap(err, "failed to write the plan")
	}
	successMessageF("Plan written to %s. Review it, then run 'octl plugin-manager apply %s --%s <text>'.", path, path, reasonFlag)
	return nil
}

func init() {
	flags := PlanPluginInstallation.Flags()
	flags.String(pluginPlanOutFlag, "", "Write the plan to this file (mode 0600) instead of standard output")
	flags.String(pluginPlanKubeContextFlag, "", "Kube context of the cluster the plugin runs in (default: the current context); recorded in the plan")
	flags.String(pluginPlanCoreNamespaceFlag, "platform-orchestrator", "Namespace of Stellwerk Core, where the Console origin, GatewayClass and UI issuer are discovered")
	flags.String(pluginPlanNamespaceFlag, "stellwerk-plugins", "Namespace of the plugin release")
	flags.String(pluginPlanReleaseFlag, "", "Name of the Helm release (default: the chart name)")
	flags.String(pluginPlanUIHostFlag, "", "Host name of the plugin UI; required when the chart serves a UI")
	flags.String(pluginPlanPullSecretFlag, "", "Image pull Secret in the plugin namespace (default: <chart name>-images)")
	flags.String(pluginPlanPluginCAIssuerFlag, "", "cert-manager ClusterIssuer of the plugin CA Core trusts (default: use the chart's existing backend TLS Secret)")
	flags.String(pluginPlanConsoleOriginFlag, "", "Console origin (default: discovered from Core's "+coreConsoleOriginKey+")")
	flags.String(pluginPlanGatewayClassFlag, "", "GatewayClass of the plugin UI (default: the class of Core's Console Gateway)")
	flags.String(pluginPlanUIIssuerFlag, "", "cert-manager ClusterIssuer of the plugin UI certificate (default: the issuer of Core's Console certificate; set explicitly empty to use an existing TLS Secret)")
	flags.String(pluginManagerWorkloadIssuerFlag, "", "ServiceAccount token issuer of the cluster, as IAM is configured (default: discovered from the cluster)")
	PluginManagerCmd.AddCommand(PlanPluginInstallation)
}
