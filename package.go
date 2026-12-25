package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/hashicorp/go-version"
)

var releaseHost = "https://releases.hashicorp.com"
var pluginDir = ".plugins"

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
	pluginDirPtr := flags.String("plugin-dir", "", "Path to custom plugins directory")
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
	if *pluginDirPtr != "" {
		pluginDir = *pluginDirPtr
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
	workDir, err := filepath.EvalSymlinks(tmpDir)
	if err != nil {
		c.ui.Error(fmt.Sprintf("Error evaluating symlinks: %s", err))
		return 1
	}
	defer os.RemoveAll(workDir)

	c.ui.Info(fmt.Sprintf("Fetching Terraform %s core package...", config.Terraform.Version))
	coreZipURL := c.coreURL(config.Terraform.Version, osName, archName)
	if err := downloadAndExtractZip(coreZipURL, workDir); err != nil {
		c.ui.Error(fmt.Sprintf("Failed to fetch core package from %s: %s", coreZipURL, err))
		return 1
	}

	if err := c.installProviders(workDir, config, osName, archName); err != nil {
		c.ui.Error(err.Error())
		return 1
	}

	outFn := c.bundleFilename(config.Terraform.Version, time.Now(), osName, archName)
	c.ui.Info(fmt.Sprintf("Creating %s ...", outFn))
	if err := zipDir(workDir, outFn); err != nil {
		c.ui.Error(err.Error())
		return 1
	}

	c.ui.Info("All done!")
	return 0
}

func (c *PackageCommand) installProviders(workDir string, config *Config, osName, archName string) error {
	pluginsRoot := filepath.Join(workDir, "plugins")
	if err := os.MkdirAll(pluginsRoot, 0o755); err != nil {
		return fmt.Errorf("failed to create plugin root directory: %w", err)
	}

	seen := make(map[string]struct{})

	for name, providerCfg := range config.Providers {
		src, err := parseProviderSource(name, providerCfg.Source)
		if err != nil {
			return fmt.Errorf("invalid provider source string: %s", providerCfg.Source)
		}

		for _, constraint := range providerCfg.Versions {
			constraintObj, err := version.NewConstraint(constraint)
			if err != nil {
				return err
			}

			if localBinary, found := findLocalProviderBinary(pluginDir, src, constraint, osName, archName); found {
				c.ui.Info(fmt.Sprintf("- Using local provider %s from %q", providerDisplay(src), pluginDir))
				v := filepath.Base(filepath.Dir(filepath.Dir(localBinary)))
				targetDir := filepath.Join(pluginsRoot, src.Host, src.Namespace, src.Type, v, fmt.Sprintf("%s_%s", osName, archName))
				if err := os.MkdirAll(targetDir, 0o755); err != nil {
					return fmt.Errorf("failed creating provider target directory: %w", err)
				}
				target := filepath.Join(targetDir, filepath.Base(localBinary))
				if err := copyFile(localBinary, target); err != nil {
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
			targetDir := filepath.Join(pluginsRoot, src.Host, src.Namespace, src.Type, selectedVersion, fmt.Sprintf("%s_%s", osName, archName))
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

func findLocalProviderBinary(root string, src providerSource, constraint string, osName, archName string) (string, bool) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", false
	}
	constraintObj, err := version.NewConstraint(constraint)
	if err != nil {
		return "", false
	}

	versionsDir := filepath.Join(absRoot, src.Host, src.Namespace, src.Type)
	entries, err := os.ReadDir(versionsDir)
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
		binDir := filepath.Join(versionsDir, entry.Name(), fmt.Sprintf("%s_%s", osName, archName))
		files, err := os.ReadDir(binDir)
		if err != nil {
			continue
		}
		for _, f := range files {
			if f.IsDir() {
				continue
			}
			if strings.HasPrefix(f.Name(), "terraform-provider-") {
				candidates = append(candidates, candidate{ver: v, bin: filepath.Join(binDir, f.Name())})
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

func (c *PackageCommand) bundleFilename(v string, t time.Time, osName, archName string) string {
	t = t.UTC()
	return fmt.Sprintf("terraform_%s-bundle%04d%02d%02d%02d_%s_%s.zip", v, t.Year(), t.Month(), t.Day(), t.Hour(), osName, archName)
}

func (c *PackageCommand) coreURL(v string, osName, archName string) string {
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
	if !strings.HasPrefix(info.DownloadURL, "https://") {
		return fmt.Errorf("unexpected non-HTTPS provider download URL")
	}

	return downloadAndExtractZip(info.DownloadURL, targetDir)
}

func getJSON(ctx context.Context, url string, out any) error {
	client := &http.Client{Timeout: 60 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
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

func downloadAndExtractZip(url, destDir string) error {
	tmpFile, err := os.CreateTemp("", "terraform-bundle-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	defer os.Remove(tmpName)
	defer tmpFile.Close()

	client := &http.Client{Timeout: 120 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected HTTP status %d from %s", resp.StatusCode, url)
	}

	if _, err := io.Copy(tmpFile, resp.Body); err != nil {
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

	destDirAbs, err := filepath.Abs(destDir)
	if err != nil {
		return err
	}

	for _, f := range r.File {
		if !filepath.IsLocal(f.Name) {
			return fmt.Errorf("unsafe zip entry %q", f.Name)
		}
		entryName := filepath.Clean(f.Name)
		target := filepath.Clean(filepath.Join(destDirAbs, entryName))
		if target != destDirAbs && !strings.HasPrefix(target, destDirAbs+string(filepath.Separator)) {
			return fmt.Errorf("unsafe zip entry path %q", f.Name)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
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
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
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
	outF, err := os.OpenFile(outFn, os.O_TRUNC|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", outFn, err)
	}
	defer outF.Close()

	outZ := zip.NewWriter(outF)
	defer outZ.Close()

	return filepath.Walk(srcDir, func(path string, info os.FileInfo, walkErr error) error {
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
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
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
