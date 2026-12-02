package command

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/pkg/errors"
	"sigs.k8s.io/yaml"
)

const (
	pluginChartMetadataFile             = "Chart.yaml"
	pluginChartValuesFile               = "values.yaml"
	pluginChartRegistrationManifestFile = "files/registration-manifest.json"
	// The plugin manifest of the package, whose SHA-256 names it. A chart
	// without it brings no licence trust.
	pluginChartPluginManifestFile = "files/plugin-manifest.json"
	// The runtime dependency's alias is the second part of every name the
	// chart gives its workload: <release>-runtime.
	pluginChartRuntimeAlias = "runtime"
	// Far above any file of the contract, far below what hurts to hold.
	pluginChartFileLimit = 4 << 20
)

var (
	pluginChartFiles   = []string{pluginChartMetadataFile, pluginChartValuesFile, pluginChartRegistrationManifestFile, pluginChartPluginManifestFile}
	pinnedOCIReference = regexp.MustCompile(`^oci://[^@]+@sha256:[0-9a-f]{64}$`)
	sha256Hex          = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// pluginChart is what a chart that follows the plugin chart contract says
// about its plugin. The contract is what lets 'plan' derive an installation
// from a chart alone: the chart name is the default release name, the
// runtime dependency has the alias "runtime", so the workload is named
// <release>-runtime, and values.yaml fixes the plugin's identity.
type pluginChart struct {
	name, version           string
	pluginID, pluginVersion string
	port                    int
	manifestSHA256          string
	audience                string
	hasUI                   bool
	registrationManifest    json.RawMessage
	// pluginManifest is files/plugin-manifest.json byte for byte, nil when
	// the chart ships none.
	pluginManifest []byte
	// licenceTrust is the licence trust the plugin manifest brings, if any.
	licenceTrust *licenceTrustDocument
}

// pluginChartReference turns the CHART argument into the reference the plan
// records: an OCI reference as it is, a local chart as an absolute path, so
// the plan still finds it from another directory.
func pluginChartReference(arg string) (string, error) {
	if strings.HasPrefix(arg, "oci://") {
		if !pinnedOCIReference.MatchString(arg) {
			return "", errors.Errorf("chart reference %s is not pinned by digest: a tag can move between plan and apply, use oci://<registry>/<chart>@sha256:<digest>", arg)
		}
		return arg, nil
	}
	path, err := filepath.Abs(arg)
	return path, errors.Wrap(err, "failed to resolve the chart path")
}

// loadPluginChart reads the chart at a recorded reference and refuses one
// that does not follow the plugin chart contract.
func loadPluginChart(ctx context.Context, reference string) (pluginChart, error) {
	files, err := readChartFiles(ctx, reference)
	if err != nil {
		return pluginChart{}, err
	}
	return parsePluginChart(reference, files)
}

// readChartFiles returns the files of the contract that the chart has.
func readChartFiles(ctx context.Context, reference string) (map[string][]byte, error) {
	if strings.HasPrefix(reference, "oci://") {
		dir, err := os.MkdirTemp("", "octl-plugin-chart-")
		if err != nil {
			return nil, errors.Wrap(err, "failed to create a directory for the chart")
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if _, err := toolOutput(ctx, "helm", "pull", reference, "--destination", dir); err != nil {
			return nil, err
		}
		archives, _ := filepath.Glob(filepath.Join(dir, "*.tgz"))
		if len(archives) != 1 {
			return nil, errors.Errorf("helm pull %s left %d chart archives, expected one", reference, len(archives))
		}
		return readChartArchive(archives[0])
	}
	info, err := os.Stat(reference)
	if err != nil {
		return nil, errors.Wrap(err, "failed to read the chart")
	}
	if info.IsDir() {
		return readChartDirectory(reference)
	}
	return readChartArchive(reference)
}

func readChartDirectory(dir string) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, name := range pluginChartFiles {
		raw, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // G304: the chart the operator named
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			return nil, errors.Wrap(err, "failed to read the chart")
		}
		files[name] = raw
	}
	return files, nil
}

func readChartArchive(path string) (map[string][]byte, error) {
	archive, err := os.Open(path) //nolint:gosec // G304: the chart the operator named
	if err != nil {
		return nil, errors.Wrap(err, "failed to read the chart")
	}
	defer func() { _ = archive.Close() }()
	unzipped, err := gzip.NewReader(archive)
	if err != nil {
		return nil, errors.Wrapf(err, "%s is neither a chart directory nor a chart archive (.tgz)", path)
	}
	files := map[string][]byte{}
	for entries := tar.NewReader(unzipped); ; {
		header, err := entries.Next()
		if err == io.EOF {
			return files, nil
		} else if err != nil {
			return nil, errors.Wrapf(err, "failed to read chart archive %s", path)
		}
		// A chart archive holds the chart in one directory named after it.
		_, name, _ := strings.Cut(header.Name, "/")
		if !slices.Contains(pluginChartFiles, name) {
			continue
		}
		if files[name], err = io.ReadAll(io.LimitReader(entries, pluginChartFileLimit)); err != nil {
			return nil, errors.Wrapf(err, "failed to read %s from chart archive %s", name, path)
		}
	}
}

// chartMetadata, chartValues and chartPluginManifest are the parts of
// Chart.yaml, values.yaml and files/plugin-manifest.json the contract is
// about.
type chartMetadata struct {
	Name         string `json:"name"`
	Version      string `json:"version"`
	Dependencies []struct {
		Alias string `json:"alias"`
	} `json:"dependencies"`
}

type chartValues struct {
	Runtime struct {
		Plugin struct {
			ID      string `json:"id"`
			Version string `json:"version"`
			Port    int    `json:"port"`
		} `json:"plugin"`
		Package struct {
			ManifestSHA256 string `json:"manifestSHA256"`
		} `json:"package"`
		WorkloadIdentity struct {
			Audience string `json:"audience"`
		} `json:"workloadIdentity"`
		UI struct {
			Enabled *bool `json:"enabled"`
		} `json:"ui"`
	} `json:"runtime"`
}

type chartPluginManifest struct {
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	Entitlement   struct {
		Trust *licenceTrustDocument `json:"trust"`
	} `json:"entitlement"`
}

// licenceTrustDocument is the part of a licence trust document (the format
// of Core's operator trust file) that a reviewer needs to see. Core verifies
// the whole document; the plan only shows it.
type licenceTrustDocument struct {
	TrustClass string `json:"trust_class"`
	Issuers    []struct {
		ID        string   `json:"id"`
		PluginIDs []string `json:"plugin_ids"`
		Keys      []struct {
			KID string `json:"kid"`
			// Unix seconds; ValidUntil 0 is no end.
			ValidFrom  int64 `json:"valid_from"`
			ValidUntil int64 `json:"valid_until"`
		} `json:"keys"`
	} `json:"issuers"`
}

func parsePluginChart(reference string, files map[string][]byte) (pluginChart, error) {
	var violations []string
	require := func(holds bool, violation string) {
		if !holds {
			violations = append(violations, violation)
		}
	}
	for _, name := range pluginChartFiles {
		require(files[name] != nil || name == pluginChartPluginManifestFile, name+" is missing")
	}
	var metadata chartMetadata
	if err := yaml.Unmarshal(files[pluginChartMetadataFile], &metadata); err != nil {
		require(false, pluginChartMetadataFile+": "+err.Error())
	}
	var values chartValues
	if err := yaml.Unmarshal(files[pluginChartValuesFile], &values); err != nil {
		require(false, pluginChartValuesFile+": "+err.Error())
	}
	hasRuntime := false
	for _, dependency := range metadata.Dependencies {
		hasRuntime = hasRuntime || dependency.Alias == pluginChartRuntimeAlias
	}
	runtime := values.Runtime
	require(metadata.Name != "" && metadata.Version != "", pluginChartMetadataFile+" lacks name or version")
	require(hasRuntime, pluginChartMetadataFile+" has no dependency with the alias "+pluginChartRuntimeAlias)
	require(runtime.Plugin.ID != "", pluginChartValuesFile+" lacks runtime.plugin.id")
	require(runtime.Plugin.Version != "", pluginChartValuesFile+" lacks runtime.plugin.version")
	require(runtime.Plugin.Port > 0, pluginChartValuesFile+" lacks runtime.plugin.port")
	require(sha256Hex.MatchString(runtime.Package.ManifestSHA256), pluginChartValuesFile+" has no runtime.package.manifestSHA256 of 64 hex characters")
	require(runtime.WorkloadIdentity.Audience != "", pluginChartValuesFile+" lacks runtime.workloadIdentity.audience")
	require(runtime.UI.Enabled != nil, pluginChartValuesFile+" lacks runtime.ui.enabled")
	require(files[pluginChartRegistrationManifestFile] == nil || json.Valid(files[pluginChartRegistrationManifestFile]), pluginChartRegistrationManifestFile+" is not JSON")
	var pluginManifest chartPluginManifest
	if raw := files[pluginChartPluginManifestFile]; raw != nil {
		sum := sha256.Sum256(raw)
		digest := hex.EncodeToString(sum[:])
		require(digest == runtime.Package.ManifestSHA256, fmt.Sprintf("%s has SHA-256 %s, not runtime.package.manifestSHA256", pluginChartPluginManifestFile, digest))
		if err := json.Unmarshal(raw, &pluginManifest); err != nil {
			require(false, pluginChartPluginManifestFile+": "+err.Error())
		} else {
			require(pluginManifest.PluginID == runtime.Plugin.ID && pluginManifest.PluginVersion == runtime.Plugin.Version,
				fmt.Sprintf("%s is %s %s, not runtime.plugin.id and .version", pluginChartPluginManifestFile, pluginManifest.PluginID, pluginManifest.PluginVersion))
		}
	}
	if len(violations) > 0 {
		return pluginChart{}, errors.Errorf("chart %s does not follow the plugin chart contract: %s", reference, strings.Join(violations, "; "))
	}
	return pluginChart{
		name: metadata.Name, version: metadata.Version,
		pluginID: runtime.Plugin.ID, pluginVersion: runtime.Plugin.Version, port: runtime.Plugin.Port,
		manifestSHA256: runtime.Package.ManifestSHA256, audience: runtime.WorkloadIdentity.Audience, hasUI: *runtime.UI.Enabled,
		registrationManifest: files[pluginChartRegistrationManifestFile], pluginManifest: files[pluginChartPluginManifestFile], licenceTrust: pluginManifest.Entitlement.Trust,
	}, nil
}
