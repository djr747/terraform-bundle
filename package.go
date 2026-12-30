package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
)

var releaseHost = "https://releases.hashicorp.com"

const openTofuReleaseHost = "https://github.com/opentofu/opentofu/releases/download"

// goosArchPattern restricts -os/-arch values to plain lowercase
// alphanumerics (linux, amd64, ...): they flow into filesystem paths and
// download URLs, so path separators and traversal segments must not pass.
var goosArchPattern = regexp.MustCompile(`^[a-z0-9]+$`)

type ui interface {
	Info(string)
	Error(string)
}

type PackageCommand struct {
	ui ui
}

func (c *PackageCommand) Run(args []string) int {
	flags := flag.NewFlagSet("package", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	osPtr := flags.String("os", "", "Target operating system")
	archPtr := flags.String("arch", "", "Target CPU architecture")
	pluginDir := flags.String("plugin-dir", ".plugins", "Path to custom plugins directory")
	if err := flags.Parse(args); err != nil {
		c.ui.Error(err.Error())
		return 1
	}

	osName := runtime.GOOS
	archName := runtime.GOARCH
	if *osPtr != "" {
		if !goosArchPattern.MatchString(*osPtr) {
			c.ui.Error(fmt.Sprintf("invalid -os value %q: expected lowercase letters and digits (e.g. linux)", *osPtr))
			return 1
		}
		osName = *osPtr
	}
	if *archPtr != "" {
		if !goosArchPattern.MatchString(*archPtr) {
			c.ui.Error(fmt.Sprintf("invalid -arch value %q: expected lowercase letters and digits (e.g. amd64)", *archPtr))
			return 1
		}
		archName = *archPtr
	}
	if *pluginDir == "" {
		*pluginDir = ".plugins"
	}

	if flags.NArg() != 1 {
		c.ui.Error("Configuration filename is required")
		return 1
	}
	configFn := flags.Arg(0)

	config, err := LoadConfigFile(configFn)
	if err != nil {
		c.ui.Error(fmt.Sprintf("Failed to read config: %s", err))
		return 1
	}

	tmpDir, err := os.MkdirTemp("", "terraform-bundle")
	if err != nil {
		c.ui.Error(fmt.Sprintf("Could not create temporary dir: %s", err))
		return 1
	}
	defer os.RemoveAll(tmpDir)
	workDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		c.ui.Error(fmt.Sprintf("Error evaluating symlinks: %s", err))
		return 1
	}
	name, display, release, _ := config.core()
	c.ui.Info(fmt.Sprintf("Fetching %s %s core package...", display, release))
	coreZipURL := coreURL(name, release, osName, archName)
	if err := downloadAndExtractZip(coreZipURL, workDir); err != nil {
		c.ui.Error(fmt.Sprintf("Failed to fetch core package from %s: %s", coreZipURL, err))
		return 1
	}

	if err := c.installProviders(workDir, config, osName, archName, *pluginDir); err != nil {
		c.ui.Error(err.Error())
		return 1
	}

	outFn := bundleFilename(name, release, time.Now(), osName, archName)
	c.ui.Info(fmt.Sprintf("Creating %s ...", outFn))
	if err := zipDir(workDir, outFn); err != nil {
		c.ui.Error(err.Error())
		return 1
	}

	c.ui.Info("All done!")
	return 0
}

func (c *PackageCommand) installProviders(workDir string, config *Config, osName, archName, pluginDir string) error {
	pluginsRoot := filepath.Join(workDir, "plugins")
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		return fmt.Errorf("failed to create plugin root directory: %w", err)
	}

	seen := make(map[string]struct{})
	_, _, _, registry := config.core()

	var localPlugins fs.FS
	if localRoot, err := os.OpenRoot(pluginDir); err == nil {
		defer localRoot.Close()
		localPlugins = localRoot.FS()
	}

	for name, providerCfg := range config.Providers {
		src, err := parseProviderSource(name, providerCfg.Source, registry)
		if err != nil {
			return fmt.Errorf("invalid provider source string: %s", providerCfg.Source)
		}
		sourcePath, err := filepath.Localize(strings.Join([]string{src.Host, src.Namespace, src.Type}, "/"))
		if err != nil {
			return fmt.Errorf("invalid provider directory for %s: %w", providerDisplay(src), err)
		}

		for _, constraint := range providerCfg.Versions {
			constraintObj, err := version.NewConstraint(constraint)
			if err != nil {
				return err
			}

			if localBinary, found := findLocalProviderBinary(localPlugins, src, constraint, osName, archName); found {
				c.ui.Info(fmt.Sprintf("- Using local provider %s from %q", providerDisplay(src), pluginDir))
				v := path.Base(path.Dir(path.Dir(localBinary)))
				targetDir := filepath.Join(pluginsRoot, sourcePath, v, fmt.Sprintf("%s_%s", osName, archName))
				if err := os.MkdirAll(targetDir, 0o755); err != nil {
					return fmt.Errorf("failed creating provider target directory: %w", err)
				}
				target := filepath.Join(targetDir, path.Base(localBinary))
				if err := copyFile(localPlugins, localBinary, target); err != nil {
					return fmt.Errorf("failed copying local provider: %w", err)
				}
				continue
			}

			c.ui.Info(fmt.Sprintf("- Finding %s versions matching %q...", providerDisplay(src), constraint))
			selectedVersion, err := resolveProviderVersion(context.Background(), src, constraintObj, osName, archName)
			if err != nil {
				return fmt.Errorf("could not retrieve the list of available versions for provider %s: %w", providerDisplay(src), err)
			}

			installKey := strings.Join([]string{src.Host, src.Namespace, src.Type, selectedVersion}, "/")
			if _, exists := seen[installKey]; exists {
				c.ui.Info(fmt.Sprintf("- Using previously-installed %s v%s", providerDisplay(src), selectedVersion))
				continue
			}
			seen[installKey] = struct{}{}

			c.ui.Info(fmt.Sprintf("- Installing %s v%s...", providerDisplay(src), selectedVersion))
			targetDir := filepath.Join(pluginsRoot, sourcePath, selectedVersion, fmt.Sprintf("%s_%s", osName, archName))
			if err := os.MkdirAll(targetDir, 0o755); err != nil {
				return fmt.Errorf("failed creating provider target directory: %w", err)
			}
			if err := downloadAndExtractProviderArchive(context.Background(), src, selectedVersion, osName, archName, targetDir); err != nil {
				return fmt.Errorf("error while installing %s v%s: %w", providerDisplay(src), selectedVersion, err)
			}
		}
	}

	return nil
}

func findLocalProviderBinary(root fs.FS, src providerSource, constraint string, osName, archName string) (string, bool) {
	if root == nil {
		return "", false
	}
	constraintObj, err := version.NewConstraint(constraint)
	if err != nil {
		return "", false
	}

	versionsDir := strings.Join([]string{src.Host, src.Namespace, src.Type}, "/")
	entries, err := fs.ReadDir(root, versionsDir)
	if err != nil {
		return "", false
	}

	type candidate struct {
		ver *version.Version
		bin string
	}
	var candidates []candidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		v, err := version.NewVersion(entry.Name())
		if err != nil || !constraintObj.Check(v) {
			continue
		}
		binDir := path.Join(versionsDir, entry.Name(), fmt.Sprintf("%s_%s", osName, archName))
		files, err := fs.ReadDir(root, binDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if !strings.HasPrefix(f.Name(), "terraform-provider-") {
				continue
			}
			bin := path.Join(binDir, f.Name())
			info, err := fs.Stat(root, bin)
			if err == nil && info.Mode().IsRegular() {
				candidates = append(candidates, candidate{ver: v, bin: bin})
			}
		}
	}

	if len(candidates) == 0 {
		return "", false
	}

	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ver.GreaterThan(candidates[j].ver)
	})
	return candidates[0].bin, true
}

func providerDisplay(src providerSource) string {
	return fmt.Sprintf("%s/%s", src.Namespace, src.Type)
}

func bundleFilename(name, v string, t time.Time, osName, archName string) string {
	return fmt.Sprintf("%s_%s-bundle%s_%s_%s.zip", name, v, t.UTC().Format("2006010215"), osName, archName)
}

func coreURL(name, v, osName, archName string) string {
	if name == "tofu" {
		return fmt.Sprintf("%s/v%s/tofu_%s_%s_%s.zip", openTofuReleaseHost, v, v, osName, archName)
	}
	return fmt.Sprintf("%s/terraform/%s/terraform_%s_%s_%s.zip", releaseHost, v, v, osName, archName)
}

type providerVersionsResponse struct {
	Versions []struct {
		Version   string `json:"version"`
		Platforms []struct {
			OS   string `json:"os"`
			Arch string `json:"arch"`
		} `json:"platforms"`
	} `json:"versions"`
}

type providerDownloadResponse struct {
	DownloadURL string `json:"download_url"`
}

func resolveProviderVersion(ctx context.Context, src providerSource, constraint version.Constraints, osName, archName string) (string, error) {
	endpoint := fmt.Sprintf("https://%s/v1/providers/%s/%s/versions", src.Host, src.Namespace, src.Type)
	var resp providerVersionsResponse
	if err := getJSON(ctx, endpoint, &resp); err != nil {
		return "", err
	}

	var matches []*version.Version
	for _, entry := range resp.Versions {
		v, err := version.NewVersion(entry.Version)
		if err != nil || !constraint.Check(v) {
			continue
		}
		for _, p := range entry.Platforms {
			if p.OS == osName && p.Arch == archName {
				matches = append(matches, v)
				break
			}
		}
	}

	if len(matches) == 0 {
		return "", fmt.Errorf("no versions match constraint %q for %s_%s", constraint.String(), osName, archName)
	}

	sort.Slice(matches, func(i, j int) bool { return matches[i].GreaterThan(matches[j]) })
	return matches[0].String(), nil
}

func downloadAndExtractProviderArchive(ctx context.Context, src providerSource, v string, osName, archName, targetDir string) error {
	endpoint := fmt.Sprintf("https://%s/v1/providers/%s/%s/%s/download/%s/%s", src.Host, src.Namespace, src.Type, v, osName, archName)
	var info providerDownloadResponse
	if err := getJSON(ctx, endpoint, &info); err != nil {
		return err
	}
	downloadURL, err := url.Parse(info.DownloadURL)
	if err != nil || checkDistributionURL(downloadURL) != nil {
		return fmt.Errorf("unexpected non-HTTPS or invalid provider download URL")
	}

	return downloadAndExtractZip(info.DownloadURL, targetDir)
}

func getJSON(ctx context.Context, url string, out any) error {
	client := &http.Client{Transport: distributionTransport, Timeout: 60 * time.Second, CheckRedirect: checkRedirect}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	if err := checkDistributionURL(req.URL); err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("unexpected HTTP status %d from %s: %s", resp.StatusCode, url, strings.TrimSpace(string(body)))
	}

	dec := json.NewDecoder(resp.Body)
	if err := dec.Decode(out); err != nil {
		return err
	}
	return nil
}

func downloadAndExtractZip(downloadURL, destDir string) error {
	tmpFile, err := os.CreateTemp("", "terraform-bundle-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	defer os.Remove(tmpName)
	defer tmpFile.Close()

	client := &http.Client{Transport: distributionTransport, Timeout: 120 * time.Second, CheckRedirect: checkRedirect}
	req, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	if err := checkDistributionURL(req.URL); err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d from %s", resp.StatusCode, downloadURL)
	}

	if _, err := io.Copy(tmpFile, resp.Body); err != nil {
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}

	return extractZip(tmpName, destDir)
}

func extractZip(zipPath, destDir string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	root, err := os.OpenRoot(destDir)
	if err != nil {
		return err
	}
	defer root.Close()

	for _, f := range r.File {
		entryName, err := filepath.Localize(strings.TrimSuffix(f.Name, "/"))
		if err != nil || strings.ContainsAny(f.Name, "\\:") {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := root.MkdirAll(entryName, 0o755); err != nil {
				return err
			}
			continue
		}
		if !f.Mode().IsRegular() {
			return fmt.Errorf("unsafe zip entry type for %q", f.Name)
		}

		if err := root.MkdirAll(filepath.Dir(entryName), 0o755); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		// Permission bits only: never propagate setuid/setgid/sticky or
		// file-type bits embedded in a zip entry into the extracted tree.
		mode := f.Mode().Perm()
		if mode == 0 {
			mode = 0o755
		}
		out, err := root.OpenFile(entryName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
		if err != nil {
			in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		inErr := in.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if inErr != nil {
			return inErr
		}
	}
	return nil
}

func zipDir(srcDir, outFn string) error {
	tmpDir, err := os.MkdirTemp(filepath.Dir(outFn), ".terraform-bundle-*")
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", outFn, err)
	}
	defer os.RemoveAll(tmpDir)
	tmpArchive := filepath.Join(tmpDir, "bundle.zip")
	outF, err := os.OpenFile(tmpArchive, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", outFn, err)
	}
	defer outF.Close()

	outZ := zip.NewWriter(outF)

	walkErr := filepath.Walk(srcDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if info.IsDir() {
			return nil
		}
		relPath, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		hdr, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		hdr.Method = zip.Deflate
		hdr.Name = filepath.ToSlash(relPath)
		w, err := outZ.CreateHeader(hdr)
		if err != nil {
			return err
		}
		r, err := os.Open(path)
		if err != nil {
			return err
		}
		defer r.Close()
		if _, err := io.Copy(w, r); err != nil {
			return err
		}
		return nil
	})
	if err := errors.Join(walkErr, outZ.Close(), outF.Close()); err != nil {
		return err
	}
	return os.Rename(tmpArchive, outFn)
}

func copyFile(root fs.FS, src, dst string) error {
	in, err := root.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("source is not a regular file")
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode())
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}
