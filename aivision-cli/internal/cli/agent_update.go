//go:build !windows || (amd64 && windows_codex_connect && !native_distribution)

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/macho"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/antgroup/ai-vision/aivision-cli/internal/account"
	"github.com/antgroup/ai-vision/aivision-cli/internal/config"
)

type collectorUpdate struct {
	Agent            string                  `json:"agent"`
	Platform         string                  `json:"platform"`
	Arch             string                  `json:"arch"`
	InstalledVersion string                  `json:"installed_version,omitempty"`
	InstalledSHA256  string                  `json:"installed_sha256,omitempty"`
	TargetVersion    string                  `json:"target_version,omitempty"`
	TargetSHA256     string                  `json:"target_sha256,omitempty"`
	CollectionMode   string                  `json:"collection_mode,omitempty"`
	VersionChange    *collectorVersionChange `json:"version_change,omitempty"`
	Status           string                  `json:"status"`
	Reason           string                  `json:"reason"`
}

type collectorVersionChange struct {
	Previous string `json:"previous"`
	Current  string `json:"current"`
}

type catalogCollector struct {
	Key           string                  `json:"key"`
	Version       string                  `json:"version"`
	VersionChange *collectorVersionChange `json:"version_change"`
	Downloads     []struct {
		Platform        string   `json:"platform"`
		Arch            string   `json:"arch"`
		TargetFilename  string   `json:"target_filename"`
		SHA256          string   `json:"sha256"`
		CollectionModes []string `json:"collection_modes"`
	} `json:"downloads"`
	Policy json.RawMessage `json:"update_policy"`
}

type collectorUpdatePolicy struct {
	Platform string   `json:"platform"`
	Arch     string   `json:"arch"`
	Versions []string `json:"affected_versions"`
	Modes    []string `json:"collection_modes"`
	Level    string   `json:"level"`
	Reason   string   `json:"reason"`
}

const checkUpdateUsage = `Usage: aiv agent check-update codex [--profile NAME] [--config-dir DIR] [--format text|json]

Compare the local macOS arm64 collector with the selected deployment. The check
uses the installed binary and saved collection mode. A running Codex session may
have a different mode. The command only reads local files and the public catalog.
An unknown result exits with status 1. All resolved decisions exit with status 0.
`

func cmdCheckUpdate(args []string) error {
	plugin := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		plugin, args = args[0], args[1:]
	}
	fs := flag.NewFlagSet("agent check-update", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(fs.Output(), checkUpdateUsage) }
	profile := fs.String("profile", os.Getenv(config.EnvProfile), "saved profile")
	dir := fs.String("config-dir", "", "Codex configuration directory")
	format := fs.String("format", "text", "text|json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if plugin == "" && fs.NArg() == 1 {
		plugin = fs.Arg(0)
	} else if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments for agent check-update")
	}
	if plugin != "codex" && plugin != "cdx" {
		return fmt.Errorf("agent check-update requires codex")
	}
	if *format != "text" && *format != "json" {
		return fmt.Errorf("--format must be text or json")
	}
	result := collectorUpdate{Agent: "codex", Platform: runtime.GOOS, Arch: runtime.GOARCH, Status: "unknown"}
	if err := result.check(context.Background(), *profile, *dir); err != nil {
		result.Reason = err.Error()
	}
	if *format == "json" {
		if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
			return err
		}
	} else {
		fmt.Printf("Codex collector (%s/%s): %s\n%s\nInstalled: %s\nDeployment target: %s\nSaved collection mode: %s\n", result.Platform, result.Arch, result.Status, result.Reason, valueOrDash(result.InstalledVersion), valueOrDash(result.TargetVersion), valueOrDash(result.CollectionMode))
	}
	if result.Status == "unknown" {
		return fmt.Errorf("collector update status is unknown; see the check result")
	}
	return nil
}

func (r *collectorUpdate) check(ctx context.Context, profile, dir string) error {
	if r.Platform != "darwin" || r.Arch != "arm64" {
		return fmt.Errorf("the Codex pilot supports macOS arm64")
	}
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("could not read the selected CLI profile")
	}
	p, ok := cfg.Get(profile)
	if !ok {
		return fmt.Errorf("the selected CLI profile does not exist")
	}
	connection := p.Spaces[p.SpaceID].Agents["codex"]
	base, err := account.NormalizeEndpoint(firstNonEmpty(connection.BaseURL, p.Endpoint))
	if err != nil {
		return fmt.Errorf("invalid deployment URL in the selected profile")
	}
	home, _ := os.UserHomeDir()
	dir = firstNonEmpty(dir, connection.ConfigDir, os.Getenv("CODEX_HOME"))
	if dir == "" {
		dir = "~/.codex"
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home == "" {
			return fmt.Errorf("could not resolve the Codex configuration directory")
		}
		dir = filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(dir, "~"), "/"))
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("could not resolve the Codex configuration directory")
	}
	managed, err := filepath.EvalSymlinks(filepath.Join(absolute, "aivision", "codex"))
	if err != nil {
		return fmt.Errorf("Codex installation directory is missing or unreadable")
	}
	if err := r.readInstalledCollector(managed); err != nil {
		return err
	}
	var ingest struct {
		Agent   string `json:"agent"`
		Base    string `json:"base_url"`
		SpaceID string `json:"space_id"`
		UUID    string `json:"agent_uuid"`
		Mode    string `json:"collection_mode"`
	}
	if err := readCollectorJSON(filepath.Join(managed, "ingest.json"), &ingest); err != nil {
		return fmt.Errorf("Codex managed configuration is missing or unreadable")
	}
	origin, err := account.NormalizeEndpoint(ingest.Base)
	if err != nil || origin != base || ingest.Agent != "codex" || (p.SpaceID != "" && ingest.SpaceID != p.SpaceID) || (connection.UUID != "" && ingest.UUID != connection.UUID) {
		return fmt.Errorf("the installed configuration does not match the selected deployment and Agent context")
	}
	r.CollectionMode = strings.ToLower(strings.TrimSpace(ingest.Mode))
	if !validCollectionMode(r.CollectionMode) {
		r.CollectionMode = ""
		return fmt.Errorf("saved collection mode is missing or invalid")
	}
	entry, err := publicCodexCollector(ctx, base)
	if err != nil {
		return err
	}
	return r.assess(entry)
}

func readCollectorJSON(path string, out any) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, out)
}

var collectorVersion = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func validCollectorVersion(v string) bool { return len(v) <= 64 && collectorVersion.MatchString(v) }

// Versions in this policy have three unsigned decimal components without leading zeros.
func olderCollectorVersion(previous, current string) bool {
	if !validCollectorVersion(previous) || !validCollectorVersion(current) {
		return false
	}
	left, right := strings.Split(previous, "."), strings.Split(current, ".")
	for i, part := range left {
		if len(part) != len(right[i]) {
			return len(part) < len(right[i])
		}
		if part != right[i] {
			return part < right[i]
		}
	}
	return false
}

func validDigest(value string) bool {
	b, err := hex.DecodeString(value)
	return err == nil && len(b) == sha256.Size && value == strings.ToLower(value)
}

func validCollectionMode(mode string) bool { return mode == "privacy" || mode == "full" }

func (r *collectorUpdate) readInstalledCollector(managed string) error {
	var record struct {
		Agent   string `json:"agent"`
		Version string `json:"version"`
		SHA256  string `json:"sha256"`
		Path    string `json:"installed_path"`
	}
	if readCollectorJSON(filepath.Join(managed, "installation.json"), &record) != nil || record.Agent != "codex" || !validDigest(record.SHA256) || !validCollectorVersion(record.Version) {
		return fmt.Errorf("Codex installation record is missing or invalid")
	}
	path, err := filepath.EvalSymlinks(record.Path)
	rel, relErr := filepath.Rel(filepath.Join(managed, "versions"), path)
	if err != nil || relErr != nil || !filepath.IsLocal(rel) || filepath.Base(path) != "cdxhooks" {
		return fmt.Errorf("installed cdxhooks artifact is outside the managed versions directory or missing")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("installed cdxhooks is not a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("could not open installed cdxhooks")
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("installed cdxhooks is not an executable file")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil || hex.EncodeToString(hash.Sum(nil)) != record.SHA256 {
		return fmt.Errorf("installed cdxhooks checksum does not match its installation record")
	}
	image, err := macho.NewFile(file)
	if err != nil || image.Cpu != macho.CpuArm64 || image.Type != macho.TypeExec {
		return fmt.Errorf("installed cdxhooks is not a macOS arm64 executable")
	}
	r.InstalledSHA256, r.InstalledVersion = record.SHA256, record.Version
	return nil
}

func publicCodexCollector(ctx context.Context, base string) (catalogCollector, error) {
	var entry catalogCollector
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/public/onboarding/catalog.json", nil)
	if err != nil {
		return entry, fmt.Errorf("invalid catalog endpoint")
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return entry, fmt.Errorf("could not reach the deployment catalog")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return entry, fmt.Errorf("deployment catalog returned HTTP %d", resp.StatusCode)
	}
	var envelope struct {
		Code *int `json:"code"`
		Data struct {
			Agents []catalogCollector `json:"agents"`
		} `json:"data"`
	}
	const maxSize = 2 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil || len(body) > maxSize || json.Unmarshal(body, &envelope) != nil || envelope.Code == nil || *envelope.Code != 0 {
		return entry, fmt.Errorf("invalid deployment catalog response")
	}
	for _, agent := range envelope.Data.Agents {
		if agent.Key != "codex" {
			continue
		}
		if entry.Key != "" {
			return entry, fmt.Errorf("deployment catalog contains multiple Codex entries")
		}
		entry = agent
	}
	if entry.Key == "" {
		return entry, fmt.Errorf("deployment catalog has no Codex entry")
	}
	return entry, nil
}

func (r *collectorUpdate) assess(entry catalogCollector) error {
	if !validCollectorVersion(entry.Version) {
		return fmt.Errorf("deployment catalog has no valid Codex target version")
	}
	r.TargetVersion = entry.Version
	if note := entry.VersionChange; note != nil && olderCollectorVersion(note.Previous, entry.Version) && note.Current == entry.Version {
		r.VersionChange = note
	}
	var supportedModes []string
	for _, download := range entry.Downloads {
		if download.Platform != r.Platform || download.Arch != r.Arch {
			continue
		}
		if r.TargetSHA256 != "" || !validDigest(download.SHA256) || download.TargetFilename != "cdxhooks" {
			return fmt.Errorf("invalid or ambiguous platform artifact in deployment catalog")
		}
		supportedModes = download.CollectionModes
		r.TargetSHA256 = download.SHA256
	}
	if r.TargetSHA256 == "" {
		return fmt.Errorf("deployment catalog has no artifact for this platform")
	}
	if r.TargetVersion == r.InstalledVersion && r.TargetSHA256 == r.InstalledSHA256 {
		r.Status, r.Reason = "on_target", "Installed version and checksum match the deployment artifact."
		return nil
	}
	if r.TargetVersion == r.InstalledVersion || r.TargetSHA256 == r.InstalledSHA256 {
		return fmt.Errorf("installed and target versions and checksums give conflicting artifact identities")
	}
	var policy collectorUpdatePolicy
	decoder := json.NewDecoder(bytes.NewReader(entry.Policy))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&policy); err != nil || policy.Platform != r.Platform || policy.Arch != r.Arch || len(policy.Versions) == 0 || len(policy.Modes) == 0 ||
		(policy.Level != "required" && policy.Level != "recommended") || strings.TrimSpace(policy.Reason) == "" || utf8.RuneCountInString(policy.Reason) > 512 || strings.ContainsFunc(policy.Reason, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return fmt.Errorf("deployment has no valid update policy for this platform")
	}
	for i, version := range policy.Versions {
		if !olderCollectorVersion(version, entry.Version) || slices.Contains(policy.Versions[:i], version) {
			return fmt.Errorf("invalid affected version in update policy")
		}
	}
	for i, mode := range policy.Modes {
		if !validCollectionMode(mode) || !slices.Contains(supportedModes, mode) || slices.Contains(policy.Modes[:i], mode) {
			return fmt.Errorf("invalid collection mode in update policy")
		}
	}
	if !slices.Contains(policy.Versions, r.InstalledVersion) || !slices.Contains(policy.Modes, r.CollectionMode) {
		r.Status, r.Reason = "unaffected", "Installed version or saved collection mode is outside the published policy."
		return nil
	}
	r.Status, r.Reason = policy.Level, policy.Reason
	return nil
}
