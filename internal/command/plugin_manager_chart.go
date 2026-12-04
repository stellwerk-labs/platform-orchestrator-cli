package command

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"os"
	"path"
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
	// Far above any file of the contract or chart archive, far below what
	// hurts to hold.
	pluginChartFileLimit    = 4 << 20
	pluginChartArchiveLimit = 32 << 20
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
	hasUIGateway            bool
	siteDefaults            map[string]any
	registrationManifest    json.RawMessage
	// pluginManifest is files/plugin-manifest.json byte for byte, nil when
	// the chart ships none.
	pluginManifest []byte
	// licenceTrust is the licence trust the plugin manifest brings, if any.
	licenceTrust *licenceTrustDocument
	// archive is the chart archive as it was read, once; archiveSHA256 is
	// the SHA-256 of these bytes.
	archive       []byte
	archiveSHA256 string
}

// pluginChartReference turns the CHART argument into the reference the plan
// records: an OCI reference as it is, a chart archive as an absolute path, so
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

// loadPluginChart reads the chart archive at a recorded reference once and
// refuses one that does not follow the plugin chart contract. A reference
// plan would not record, such as an OCI tag or a relative path, is refused
// before anything is read.
func loadPluginChart(ctx context.Context, reference string) (pluginChart, error) {
	if recorded, err := pluginChartReference(reference); err != nil {
		return pluginChart{}, err
	} else if recorded != reference {
		return pluginChart{}, errors.Errorf("chart reference %s is not the absolute path of a chart archive", reference)
	}
	archive, err := readChartArchive(ctx, reference)
	if err != nil {
		return pluginChart{}, err
	}
	files, err := chartArchiveFiles(reference, archive)
	if err != nil {
		return pluginChart{}, err
	}
	chart, err := parsePluginChart(reference, files)
	if err != nil {
		return pluginChart{}, err
	}
	chart.archive, chart.archiveSHA256 = archive, fmt.Sprintf("%x", sha256.Sum256(archive))
	return chart, nil
}

// readChartArchive returns the bytes of the chart archive: helm pulls an OCI
// reference, a local archive is read as it is. A chart directory is refused:
// its files can change between plan and apply without anything to compare.
func readChartArchive(ctx context.Context, reference string) ([]byte, error) {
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
		reference = archives[0]
	}
	file, err := os.Open(reference) //nolint:gosec // G304: the chart the operator named
	if err != nil {
		return nil, errors.Wrap(err, "failed to read the chart")
	}
	defer func() { _ = file.Close() }()
	if info, err := file.Stat(); err != nil {
		return nil, errors.Wrap(err, "failed to read the chart")
	} else if info.IsDir() {
		return nil, errors.Errorf("chart %s is a directory: plan the archive 'helm package' makes of it, so that apply deploys exactly the reviewed bytes", reference)
	}
	return readLimited(file, pluginChartArchiveLimit, "chart archive "+reference)
}

// readLimited reads all of r, but fails rather than truncate past limit.
func readLimited(r io.Reader, limit int64, what string) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, errors.Wrapf(err, "failed to read %s", what)
	} else if int64(len(raw)) > limit {
		return nil, errors.Errorf("%s is larger than %d MiB", what, limit>>20)
	}
	return raw, nil
}

// chartArchiveFiles returns the files of the contract that a chart archive
// has. Entry names are normalized as Helm's loader does: the first path
// element is the chart directory, the rest is cleaned, and an entry outside
// the chart directory refuses the archive. So octl reads the files Helm
// deploys; an archive with one of them twice is refused.
func chartArchiveFiles(reference string, archive []byte) (map[string][]byte, error) {
	unzipped, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, errors.Wrapf(err, "%s is no chart archive (.tgz)", reference)
	}
	files := map[string][]byte{}
	for entries := tar.NewReader(unzipped); ; {
		header, err := entries.Next()
		if err == io.EOF {
			return files, nil
		} else if err != nil {
			return nil, errors.Wrapf(err, "failed to read chart archive %s", reference)
		}
		if header.FileInfo().IsDir() || header.Typeflag == tar.TypeXGlobalHeader || header.Typeflag == tar.TypeXHeader {
			continue
		}
		_, rest, _ := strings.Cut(header.Name, "/")
		name := path.Clean(rest)
		if strings.Contains(header.Name, `\`) || path.IsAbs(rest) || name == "." || strings.HasPrefix(name, "..") {
			return nil, errors.Errorf("chart archive %s has an entry outside its chart directory: %q", reference, header.Name)
		}
		if !slices.Contains(pluginChartFiles, name) {
			continue
		}
		if _, twice := files[name]; twice {
			return nil, errors.Errorf("chart archive %s has %s twice", reference, name)
		}
		if files[name], err = readLimited(entries, pluginChartFileLimit, name+" in chart archive "+reference); err != nil {
			return nil, err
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
			Gateway struct {
				Enabled bool `json:"enabled"`
			} `json:"gateway"`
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
			KID          string `json:"kid"`
			PublicKeyPEM string `json:"public_key_pem"`
			// Unix seconds; ValidUntil 0 is no end.
			ValidFrom  int64 `json:"valid_from"`
			ValidUntil int64 `json:"valid_until"`
			// publicKeySHA256 is the SHA-256 of the public key in DER, the
			// fingerprint a publisher announces.
			publicKeySHA256 string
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
	var siteDefaults map[string]any
	if err := yaml.Unmarshal(files[pluginChartValuesFile], &values); err != nil {
		require(false, pluginChartValuesFile+": "+err.Error())
	} else if err := yaml.Unmarshal(files[pluginChartValuesFile], &siteDefaults); err != nil {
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
	if raw := files[pluginChartRegistrationManifestFile]; raw != nil {
		var registration struct{ ID, Version string }
		if err := json.Unmarshal(raw, &registration); err != nil {
			require(false, pluginChartRegistrationManifestFile+" is not JSON")
		} else {
			require(registration.ID == runtime.Plugin.ID && registration.Version == runtime.Plugin.Version,
				fmt.Sprintf("%s is %s %s, not runtime.plugin.id and .version", pluginChartRegistrationManifestFile, registration.ID, registration.Version))
		}
	}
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
			if trust := pluginManifest.Entitlement.Trust; trust != nil {
				for i := range trust.Issuers {
					for j := range trust.Issuers[i].Keys {
						key := &trust.Issuers[i].Keys[j]
						block, _ := pem.Decode([]byte(key.PublicKeyPEM))
						require(block != nil, fmt.Sprintf("%s: key %s of issuer %s has no PEM public key", pluginChartPluginManifestFile, key.KID, trust.Issuers[i].ID))
						if block != nil {
							key.publicKeySHA256 = fmt.Sprintf("%x", sha256.Sum256(block.Bytes))
						}
					}
				}
			}
		}
	}
	if len(violations) > 0 {
		return pluginChart{}, errors.Errorf("chart %s does not follow the plugin chart contract: %s", reference, strings.Join(violations, "; "))
	}
	return pluginChart{
		name: metadata.Name, version: metadata.Version,
		pluginID: runtime.Plugin.ID, pluginVersion: runtime.Plugin.Version, port: runtime.Plugin.Port,
		manifestSHA256: runtime.Package.ManifestSHA256, audience: runtime.WorkloadIdentity.Audience, hasUI: *runtime.UI.Enabled, hasUIGateway: runtime.UI.Gateway.Enabled,
		siteDefaults:         siteDefaults,
		registrationManifest: files[pluginChartRegistrationManifestFile], pluginManifest: files[pluginChartPluginManifestFile], licenceTrust: pluginManifest.Entitlement.Trust,
	}, nil
}
