package dist_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

func readRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	p := filepath.Join(repoRoot(t), rel)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return b
}

type goreleaserConfig struct {
	Version     int    `yaml:"version"`
	ProjectName string `yaml:"project_name"`
	Builds      []struct {
		ID      string   `yaml:"id"`
		Main    string   `yaml:"main"`
		Binary  string   `yaml:"binary"`
		Env     []string `yaml:"env"`
		Goos    []string `yaml:"goos"`
		Goarch  []string `yaml:"goarch"`
		Ignore  []any    `yaml:"ignore"`
		Flags   []string `yaml:"flags"`
		Ldflags []string `yaml:"ldflags"`
	} `yaml:"builds"`
	Archives []struct {
		ID              string   `yaml:"id"`
		NameTemplate    string   `yaml:"name_template"`
		Formats         []string `yaml:"formats"`
		FormatOverrides []struct {
			Goos    string   `yaml:"goos"`
			Formats []string `yaml:"formats"`
		} `yaml:"format_overrides"`
	} `yaml:"archives"`
	Checksum struct {
		NameTemplate string `yaml:"name_template"`
		Algorithm    string `yaml:"algorithm"`
	} `yaml:"checksum"`
	DockersV2 []struct {
		ID         string            `yaml:"id"`
		Dockerfile string            `yaml:"dockerfile"`
		Images     []string          `yaml:"images"`
		Platforms  []string          `yaml:"platforms"`
		Labels     map[string]string `yaml:"labels"`
	} `yaml:"dockers_v2"`
	SBOMs []struct {
		ID        string   `yaml:"id"`
		Artifacts string   `yaml:"artifacts"`
		Cmd       string   `yaml:"cmd"`
		Documents []string `yaml:"documents"`
		Args      []string `yaml:"args"`
	} `yaml:"sboms"`
	Signs []struct {
		ID          string   `yaml:"id"`
		Cmd         string   `yaml:"cmd"`
		Artifacts   string   `yaml:"artifacts"`
		Signature   string   `yaml:"signature"`
		Certificate string   `yaml:"certificate"`
		Args        []string `yaml:"args"`
	} `yaml:"signs"`
	DockerSigns []struct {
		ID        string   `yaml:"id"`
		Cmd       string   `yaml:"cmd"`
		Artifacts string   `yaml:"artifacts"`
		Args      []string `yaml:"args"`
	} `yaml:"docker_signs"`
	HomebrewCasks []struct {
		Name       string   `yaml:"name"`
		Binaries   []string `yaml:"binaries"`
		Repository struct {
			Owner string `yaml:"owner"`
			Name  string `yaml:"name"`
		} `yaml:"repository"`
	} `yaml:"homebrew_casks"`
	Brews []any `yaml:"brews"`
	After struct {
		Hooks []string `yaml:"hooks"`
	} `yaml:"after"`
}

func parseGoreleaser(t *testing.T) goreleaserConfig {
	t.Helper()
	var cfg goreleaserConfig
	if err := yaml.Unmarshal(readRepoFile(t, ".goreleaser.yaml"), &cfg); err != nil {
		t.Fatalf("parse .goreleaser.yaml: %v", err)
	}
	return cfg
}

// T-15-01-1
// FR-100 AC1
// NFR-PORT-1
func TestDist_Goreleaser_StaticBuildsSixTargets(t *testing.T) {
	cfg := parseGoreleaser(t)
	if cfg.Version != 2 {
		t.Fatalf("goreleaser version = %d, want 2", cfg.Version)
	}
	if len(cfg.Builds) != 1 {
		t.Fatalf("builds count = %d, want 1", len(cfg.Builds))
	}
	b := cfg.Builds[0]
	if b.ID != "threads-instagram-mcp" {
		t.Errorf("build id = %q, want threads-instagram-mcp", b.ID)
	}
	if b.Main != "./cmd/threads-instagram-mcp" {
		t.Errorf("build main = %q, want ./cmd/threads-instagram-mcp", b.Main)
	}
	t.Run("cgo_disabled", func(t *testing.T) {
		if !slices.Contains(b.Env, "CGO_ENABLED=0") {
			t.Fatalf("env %v must contain CGO_ENABLED=0", b.Env)
		}
	})
	t.Run("six_targets", func(t *testing.T) {
		wantGoos := []string{"darwin", "linux", "windows"}
		wantGoarch := []string{"amd64", "arm64"}
		gotGoos := slices.Clone(b.Goos)
		gotGoarch := slices.Clone(b.Goarch)
		slices.Sort(gotGoos)
		slices.Sort(gotGoarch)
		if !slices.Equal(gotGoos, wantGoos) {
			t.Fatalf("goos = %v, want %v", gotGoos, wantGoos)
		}
		if !slices.Equal(gotGoarch, wantGoarch) {
			t.Fatalf("goarch = %v, want %v", gotGoarch, wantGoarch)
		}
	})
	t.Run("no_ignore", func(t *testing.T) {
		if len(b.Ignore) != 0 {
			t.Fatalf("ignore must be empty, got %v", b.Ignore)
		}
	})
	t.Run("trimpath", func(t *testing.T) {
		if !slices.Contains(b.Flags, "-trimpath") {
			t.Fatalf("flags %v must contain -trimpath", b.Flags)
		}
	})
	t.Run("ldflags", func(t *testing.T) {
		joined := strings.Join(b.Ldflags, " ")
		for _, want := range []string{"-s", "-w", "-X main.version={{.Version}}", "-X main.commit={{.ShortCommit}}"} {
			if !strings.Contains(joined, want) {
				t.Errorf("ldflags %q missing %q", joined, want)
			}
		}
	})
}

// T-15-01-2
// FR-100 AC1
func TestDist_Goreleaser_ArchivesAndChecksums(t *testing.T) {
	cfg := parseGoreleaser(t)
	if len(cfg.Archives) == 0 {
		t.Fatal("archives must be configured")
	}
	a := cfg.Archives[0]
	if a.NameTemplate != "threads-instagram-mcp_{{ .Os }}_{{ .Arch }}" {
		t.Errorf("archive name_template = %q, want threads-instagram-mcp_{{ .Os }}_{{ .Arch }}", a.NameTemplate)
	}
	if !slices.Contains(a.Formats, "tar.gz") {
		t.Errorf("archive formats %v must include tar.gz", a.Formats)
	}
	winZip := false
	for _, fo := range a.FormatOverrides {
		if fo.Goos == "windows" && slices.Contains(fo.Formats, "zip") {
			winZip = true
		}
	}
	if !winZip {
		t.Errorf("archives must override windows format to zip")
	}
	if cfg.Checksum.NameTemplate != "checksums.txt" {
		t.Errorf("checksum name_template = %q, want checksums.txt", cfg.Checksum.NameTemplate)
	}
	if cfg.Checksum.Algorithm != "sha256" {
		t.Errorf("checksum algorithm = %q, want sha256", cfg.Checksum.Algorithm)
	}
}

// T-15-01-3
// FR-100 AC1
func TestDist_Docker_DistrolessStaticNonroot(t *testing.T) {
	cfg := parseGoreleaser(t)
	if len(cfg.DockersV2) != 1 {
		t.Fatalf("dockers_v2 count = %d, want 1", len(cfg.DockersV2))
	}
	d := cfg.DockersV2[0]
	gotPlatforms := slices.Clone(d.Platforms)
	slices.Sort(gotPlatforms)
	wantPlatforms := []string{"linux/amd64", "linux/arm64"}
	if !slices.Equal(gotPlatforms, wantPlatforms) {
		t.Errorf("dockers_v2 platforms = %v, want %v", gotPlatforms, wantPlatforms)
	}

	lines := strings.Split(string(readRepoFile(t, "Dockerfile")), "\n")
	lastFromIdx := -1
	lastFromLine := ""
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(trimmed), "FROM ") {
			lastFromIdx = i
			lastFromLine = trimmed
		}
	}
	if lastFromIdx < 0 {
		t.Fatal("Dockerfile has no FROM instruction")
	}
	if !strings.Contains(lastFromLine, "gcr.io/distroless/static-debian12:nonroot") {
		t.Errorf("final FROM = %q, want gcr.io/distroless/static-debian12:nonroot", lastFromLine)
	}

	hasUser := false
	hasEntrypoint := false
	for _, line := range lines[lastFromIdx+1:] {
		trimmed := strings.TrimSpace(line)
		upper := strings.ToUpper(trimmed)
		if strings.HasPrefix(upper, "RUN ") {
			t.Errorf("final stage must not contain RUN instruction: %q", trimmed)
		}
		if strings.HasPrefix(upper, "USER ") && strings.Contains(trimmed, "nonroot:nonroot") {
			hasUser = true
		}
		if strings.HasPrefix(upper, "ENTRYPOINT ") && strings.Contains(trimmed, `"/threads-instagram-mcp"`) {
			hasEntrypoint = true
		}
	}
	if !hasUser {
		t.Errorf("final stage missing USER nonroot:nonroot")
	}
	if !hasEntrypoint {
		t.Errorf(`final stage missing ENTRYPOINT ["/threads-instagram-mcp"]`)
	}
}

// T-15-01-4
// FR-100 AC1
func TestDist_MCPB_ManifestBinaryServer(t *testing.T) {
	var manifest struct {
		DXTVersion      string `json:"dxt_version"`
		ManifestVersion string `json:"manifest_version"`
		Name            string `json:"name"`
		Version         string `json:"version"`
		Description     string `json:"description"`
		Server          struct {
			Type       string `json:"type"`
			EntryPoint string `json:"entry_point"`
			MCPConfig  struct {
				Command           string `json:"command"`
				Args              []string `json:"args"`
				PlatformOverrides map[string]struct {
					Command string `json:"command"`
				} `json:"platform_overrides"`
			} `json:"mcp_config"`
		} `json:"server"`
		UserConfig map[string]any `json:"user_config"`
		Tools      []any          `json:"tools"`
	}
	if err := json.Unmarshal(readRepoFile(t, "mcpb/manifest.json"), &manifest); err != nil {
		t.Fatalf("parse mcpb/manifest.json: %v", err)
	}
	if manifest.Name != "threads-instagram-mcp" {
		t.Errorf("name = %q, want threads-instagram-mcp", manifest.Name)
	}
	if manifest.Version == "" {
		t.Error("version must not be empty")
	}
	if manifest.DXTVersion == "" && manifest.ManifestVersion == "" {
		t.Error("dxt_version or manifest_version must be set")
	}
	if manifest.Server.Type != "binary" {
		t.Errorf("server.type = %q, want binary", manifest.Server.Type)
	}
	if !slices.Equal(manifest.Server.MCPConfig.Args, []string{"serve", "--mode=local"}) {
		t.Errorf("server.mcp_config.args = %v, want [serve --mode=local]", manifest.Server.MCPConfig.Args)
	}
	for _, plat := range []string{"darwin", "linux", "win32"} {
		if _, ok := manifest.Server.MCPConfig.PlatformOverrides[plat]; !ok {
			t.Errorf("server.mcp_config.platform_overrides missing %q", plat)
		}
	}
	if len(manifest.UserConfig) == 0 {
		t.Error("user_config must not be empty")
	}
	if len(manifest.Tools) == 0 {
		t.Error("tools must not be empty")
	}

	rawGR := string(readRepoFile(t, ".goreleaser.yaml"))
	if !strings.Contains(rawGR, ".mcpb") {
		t.Error(".goreleaser.yaml must contain a step that produces *.mcpb bundles")
	}
}

// T-15-01-5
// FR-100 AC1
func TestDist_Homebrew_CaskInTap(t *testing.T) {
	cfg := parseGoreleaser(t)
	if len(cfg.HomebrewCasks) == 0 {
		t.Fatal("homebrew_casks must be configured (brews alone is deprecated)")
	}
	if len(cfg.Brews) != 0 {
		t.Errorf("deprecated brews key must not be used alongside homebrew_casks")
	}
	c := cfg.HomebrewCasks[0]
	if c.Repository.Name != "homebrew-tap" {
		t.Errorf("homebrew_casks repository.name = %q, want homebrew-tap", c.Repository.Name)
	}
	if !slices.Contains(c.Binaries, "threads-instagram-mcp") {
		t.Errorf("homebrew_casks binaries %v must contain threads-instagram-mcp", c.Binaries)
	}
}

// T-15-01-6
// FR-100 AC1
// NFR-PORT-2
func TestDist_NpmWrapper_PackageShape(t *testing.T) {
	var pkg struct {
		Name         string            `json:"name"`
		Version      string            `json:"version"`
		MCPName      string            `json:"mcpName"`
		Bin          map[string]string `json:"bin"`
		Dependencies map[string]string `json:"dependencies"`
		Scripts      map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(readRepoFile(t, "npm/package.json"), &pkg); err != nil {
		t.Fatalf("parse npm/package.json: %v", err)
	}
	if pkg.Name != "threads-instagram-mcp" {
		t.Errorf("name = %q, want threads-instagram-mcp", pkg.Name)
	}
	if pkg.Bin["threads-instagram-mcp"] != "bin/threads-instagram-mcp.js" {
		t.Errorf("bin.threads-instagram-mcp = %q, want bin/threads-instagram-mcp.js", pkg.Bin["threads-instagram-mcp"])
	}
	if len(pkg.Dependencies) != 0 {
		t.Errorf("dependencies must be empty, got %v", pkg.Dependencies)
	}
	for _, forbidden := range []string{"preinstall", "install", "postinstall"} {
		if _, exists := pkg.Scripts[forbidden]; exists {
			t.Errorf("npm/package.json must not define %q script", forbidden)
		}
	}
}

// T-15-01-7
// FR-100 AC1
// NFR-PORT-2
func TestDist_NpmWrapper_PlatformMapping(t *testing.T) {
	launcherPath := filepath.Join(repoRoot(t), "npm", "bin", "threads-instagram-mcp.js")
	cases := []struct {
		platform string
		arch     string
		want     string
		wantErr  string
	}{
		{"darwin", "x64", "threads-instagram-mcp_darwin_amd64.tar.gz", ""},
		{"darwin", "arm64", "threads-instagram-mcp_darwin_arm64.tar.gz", ""},
		{"linux", "x64", "threads-instagram-mcp_linux_amd64.tar.gz", ""},
		{"linux", "arm64", "threads-instagram-mcp_linux_arm64.tar.gz", ""},
		{"win32", "x64", "threads-instagram-mcp_windows_amd64.zip", ""},
		{"win32", "arm64", "threads-instagram-mcp_windows_arm64.zip", ""},
		{"freebsd", "x64", "", "unsupported platform freebsd/x64"},
	}

	for _, tc := range cases {
		t.Run(tc.platform+"_"+tc.arch, func(t *testing.T) {
			script := fmt.Sprintf(`const m = require(%q); process.stdout.write(m.assetName(%q, %q));`, launcherPath, tc.platform, tc.arch)
			cmd := exec.Command("node", "-e", script)
			out, err := cmd.CombinedOutput()
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got success: %s", tc.wantErr, out)
				}
				if !strings.Contains(string(out), tc.wantErr) {
					t.Fatalf("error output = %q, want substring %q", string(out), tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("node assetName(%s,%s) failed: %v\n%s", tc.platform, tc.arch, err, out)
			}
			if string(out) != tc.want {
				t.Errorf("assetName(%s,%s) = %q, want %q", tc.platform, tc.arch, string(out), tc.want)
			}
		})
	}
}

func makeTarGz(t *testing.T, filename string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	hdr := &tar.Header{
		Name: filename,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatalf("tar WriteHeader: %v", err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatalf("tar Write: %v", err)
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip Close: %v", err)
	}
	return buf.Bytes()
}

// T-15-01-8
// FR-100 AC1
// NFR-PORT-2
func TestDist_NpmWrapper_VerifiesChecksumAndRuns(t *testing.T) {
	archiveName := "threads-instagram-mcp_linux_amd64.tar.gz"
	scriptBody := "#!/bin/sh\necho \"threads-instagram-mcp 0.0.0-test\"\n"
	archiveBytes := makeTarGz(t, "threads-instagram-mcp", []byte(scriptBody))
	sum := sha256.Sum256(archiveBytes)
	checksumLine := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			_, _ = w.Write([]byte(checksumLine))
		case "/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	launcherPath := filepath.Join(repoRoot(t), "npm", "bin", "threads-instagram-mcp.js")
	cmd := exec.Command("node", launcherPath, "--version")
	cmd.Env = append(os.Environ(),
		"THREADS_INSTAGRAM_MCP_DOWNLOAD_BASE="+srv.URL,
		"THREADS_INSTAGRAM_MCP_CACHE_DIR="+cacheDir,
		"THREADS_INSTAGRAM_MCP_PLATFORM=linux",
		"THREADS_INSTAGRAM_MCP_ARCH=x64",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("wrapper failed: %v\n%s", err, out)
	}
	if strings.TrimSpace(string(out)) != "threads-instagram-mcp 0.0.0-test" {
		t.Fatalf("wrapper output = %q, want %q", strings.TrimSpace(string(out)), "threads-instagram-mcp 0.0.0-test")
	}
}

// T-15-01-9
// FR-100 AC1
// NFR-PORT-2
func TestDist_NpmWrapper_RejectsChecksumMismatch(t *testing.T) {
	archiveName := "threads-instagram-mcp_linux_amd64.tar.gz"
	markerFile := filepath.Join(t.TempDir(), "should-not-exist")
	scriptBody := fmt.Sprintf("#!/bin/sh\ntouch %q\necho \"should not run\"\n", markerFile)
	archiveBytes := makeTarGz(t, "threads-instagram-mcp", []byte(scriptBody))
	sum := sha256.Sum256(archiveBytes)
	badHex := hex.EncodeToString(sum[:])
	if badHex[len(badHex)-1] == '0' {
		badHex = badHex[:len(badHex)-1] + "1"
	} else {
		badHex = badHex[:len(badHex)-1] + "0"
	}
	checksumLine := fmt.Sprintf("%s  %s\n", badHex, archiveName)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/checksums.txt":
			_, _ = w.Write([]byte(checksumLine))
		case "/" + archiveName:
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cacheDir := t.TempDir()
	launcherPath := filepath.Join(repoRoot(t), "npm", "bin", "threads-instagram-mcp.js")
	cmd := exec.Command("node", launcherPath, "--version")
	cmd.Env = append(os.Environ(),
		"THREADS_INSTAGRAM_MCP_DOWNLOAD_BASE="+srv.URL,
		"THREADS_INSTAGRAM_MCP_CACHE_DIR="+cacheDir,
		"THREADS_INSTAGRAM_MCP_PLATFORM=linux",
		"THREADS_INSTAGRAM_MCP_ARCH=x64",
	)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatalf("expected exit 1 on checksum mismatch, got exit 0; stdout=%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "checksum mismatch") {
		t.Fatalf("stderr = %q, want substring 'checksum mismatch'", stderr.String())
	}
	if _, statErr := os.Stat(markerFile); !os.IsNotExist(statErr) {
		t.Fatalf("downloaded binary was executed despite checksum mismatch")
	}
	entries, readErr := os.ReadDir(cacheDir)
	if readErr != nil {
		t.Fatalf("read cache dir: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("cache dir must be empty after checksum mismatch, got %v", entries)
	}
}

// T-15-02-1
// FR-100 AC3
func TestDist_Goreleaser_CosignKeylessSigning(t *testing.T) {
	cfg := parseGoreleaser(t)
	t.Run("signs_checksum", func(t *testing.T) {
		if len(cfg.Signs) == 0 {
			t.Fatal("signs must be configured")
		}
		s := cfg.Signs[0]
		if s.Cmd != "cosign" {
			t.Errorf("signs[0].cmd = %q, want cosign", s.Cmd)
		}
		if s.Artifacts != "checksum" {
			t.Errorf("signs[0].artifacts = %q, want checksum", s.Artifacts)
		}
		if !slices.Contains(s.Args, "sign-blob") {
			t.Errorf("signs[0].args %v must include sign-blob", s.Args)
		}
	})
	t.Run("keyless_no_key_arg", func(t *testing.T) {
		for _, arg := range cfg.Signs[0].Args {
			if strings.HasPrefix(arg, "--key") {
				t.Errorf("signs[0].args must be keyless (no --key), found %q", arg)
			}
		}
	})
	t.Run("yes_flag", func(t *testing.T) {
		if !slices.Contains(cfg.Signs[0].Args, "--yes") {
			t.Errorf("signs[0].args %v must include --yes", cfg.Signs[0].Args)
		}
	})
	t.Run("docker_signs_all", func(t *testing.T) {
		if len(cfg.DockerSigns) == 0 {
			t.Fatal("docker_signs must be configured")
		}
		ds := cfg.DockerSigns[0]
		if ds.Cmd != "cosign" {
			t.Errorf("docker_signs[0].cmd = %q, want cosign", ds.Cmd)
		}
		if ds.Artifacts != "all" {
			t.Errorf("docker_signs[0].artifacts = %q, want all", ds.Artifacts)
		}
	})
}

// T-15-02-2
// FR-100 AC3
// NFR-SEC-6
func TestDist_Goreleaser_SBOMPerArchive(t *testing.T) {
	cfg := parseGoreleaser(t)
	if len(cfg.SBOMs) == 0 {
		t.Fatal("sboms must be configured")
	}
	sb := cfg.SBOMs[0]
	if sb.Artifacts != "archive" {
		t.Errorf("sboms[0].artifacts = %q, want archive", sb.Artifacts)
	}
	if sb.Cmd != "syft" {
		t.Errorf("sboms[0].cmd = %q, want syft", sb.Cmd)
	}
	if len(sb.Documents) == 0 || !strings.HasSuffix(sb.Documents[0], ".sbom.json") {
		t.Errorf("sboms[0].documents %v must end with .sbom.json", sb.Documents)
	}
	if !strings.Contains(strings.Join(sb.Args, " "), "spdx-json") {
		t.Errorf("sboms[0].args %v must emit spdx-json", sb.Args)
	}
}

type workflowDoc struct {
	Name string `yaml:"name"`
	On   struct {
		Push struct {
			Tags []string `yaml:"tags"`
		} `yaml:"push"`
		Release struct {
			Types []string `yaml:"types"`
		} `yaml:"release"`
	} `yaml:"on"`
	Jobs map[string]struct {
		Needs       any               `yaml:"needs"`
		RunsOn      string            `yaml:"runs-on"`
		Permissions map[string]string `yaml:"permissions"`
		Strategy    struct {
			Matrix map[string]any `yaml:"matrix"`
		} `yaml:"strategy"`
		Steps []struct {
			Name            string `yaml:"name"`
			Uses            string `yaml:"uses"`
			Run             string `yaml:"run"`
			ContinueOnError bool   `yaml:"continue-on-error"`
		} `yaml:"steps"`
	} `yaml:"jobs"`
}

// T-15-02-3
// FR-100 AC3
// NFR-SEC-6
func TestDist_ReleaseWorkflow_PermissionsSigningAttestationAndRegistry(t *testing.T) {
	raw := readRepoFile(t, ".github/workflows/release.yml")
	var wf workflowDoc
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse release.yml: %v", err)
	}
	if !slices.Contains(wf.On.Push.Tags, "v*") {
		t.Errorf("release.yml must trigger on push tags v*, got %v", wf.On.Push.Tags)
	}
	relJob, ok := wf.Jobs["release"]
	if !ok {
		t.Fatal("release.yml missing release job")
	}
	wantPerms := map[string]string{
		"contents":     "write",
		"id-token":     "write",
		"packages":     "write",
		"attestations": "write",
	}
	for k, want := range wantPerms {
		if relJob.Permissions[k] != want {
			t.Errorf("release job permission %q = %q, want %q", k, relJob.Permissions[k], want)
		}
	}

	pinnedSHA := regexp.MustCompile(`@[0-9a-f]{40}$`)
	hasGoreleaser := false
	hasCosign := false
	hasSyft := false
	hasAttest := false
	for jobName, job := range wf.Jobs {
		for _, step := range job.Steps {
			if step.ContinueOnError {
				t.Errorf("job %q step %q must not use continue-on-error", jobName, step.Name)
			}
			if step.Uses != "" {
				if !pinnedSHA.MatchString(step.Uses) {
					t.Errorf("job %q uses unpinned action %q", jobName, step.Uses)
				}
				if strings.HasPrefix(step.Uses, "goreleaser/goreleaser-action@") {
					hasGoreleaser = true
				}
				if strings.HasPrefix(step.Uses, "sigstore/cosign-installer@") {
					hasCosign = true
				}
				if strings.HasPrefix(step.Uses, "anchore/sbom-action/") {
					hasSyft = true
				}
				if strings.HasPrefix(step.Uses, "actions/attest-build-provenance@") {
					hasAttest = true
				}
			}
		}
	}
	if !hasGoreleaser || !hasCosign || !hasSyft || !hasAttest {
		t.Errorf("release.yml missing required steps: goreleaser=%t cosign=%t syft=%t attest=%t",
			hasGoreleaser, hasCosign, hasSyft, hasAttest)
	}

	regJob, ok := wf.Jobs["registry-publish"]
	if !ok {
		t.Fatal("release.yml missing registry-publish job (STORY-15-08)")
	}
	regRuns := ""
	for _, s := range regJob.Steps {
		regRuns += "\n" + s.Run
	}
	if !strings.Contains(regRuns, "mcp-publisher publish") {
		t.Error("registry-publish job must run mcp-publisher publish")
	}
}

// T-15-03-1
// FR-100 AC2
// NFR-PERF-1
// NFR-PERF-4
func TestDist_InstallMatrixWorkflow_CleanRunnersAndPerfReport(t *testing.T) {
	raw := readRepoFile(t, ".github/workflows/install-matrix.yml")
	var wf workflowDoc
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatalf("parse install-matrix.yml: %v", err)
	}
	if !slices.Contains(wf.On.Release.Types, "published") {
		t.Errorf("install-matrix.yml must trigger on release published, got %v", wf.On.Release.Types)
	}
	npxJob, ok := wf.Jobs["npx"]
	if !ok {
		t.Fatal("install-matrix.yml missing npx job")
	}
	rawText := string(raw)
	for _, runner := range []string{"ubuntu-latest", "macos-latest", "windows-latest"} {
		if !strings.Contains(rawText, runner) {
			t.Errorf("install-matrix.yml missing runner %q", runner)
		}
	}
	for _, s := range npxJob.Steps {
		if strings.HasPrefix(s.Uses, "actions/setup-go") || strings.HasPrefix(s.Uses, "actions/checkout") {
			t.Errorf("npx clean-runner job must not use %q", s.Uses)
		}
	}
	perfJob, ok := wf.Jobs["perf-report"]
	if !ok {
		t.Fatal("install-matrix.yml missing perf-report job")
	}
	foundPerfCmd := false
	for _, s := range perfJob.Steps {
		if strings.Contains(s.Run, "tools/perfreport") {
			foundPerfCmd = true
		}
	}
	if !foundPerfCmd {
		t.Error("perf-report job must invoke tools/perfreport")
	}
}

// validateJSONSchema evaluates the subset of JSON Schema Draft 2020-12 used by
// spec/dist/testdata/server.schema.json.
func validateJSONSchema(schema map[string]any, value any, path string) []string {
	var errs []string
	if wantType, ok := schema["type"].(string); ok {
		switch wantType {
		case "object":
			if _, ok := value.(map[string]any); !ok {
				return []string{fmt.Sprintf("%s: expected object", path)}
			}
		case "array":
			if _, ok := value.([]any); !ok {
				return []string{fmt.Sprintf("%s: expected array", path)}
			}
		case "string":
			if _, ok := value.(string); !ok {
				return []string{fmt.Sprintf("%s: expected string", path)}
			}
		}
	}
	if wantConst, ok := schema["const"]; ok {
		if value != wantConst {
			errs = append(errs, fmt.Sprintf("%s: got %v, want const %v", path, value, wantConst))
		}
	}
	if enumVals, ok := schema["enum"].([]any); ok {
		if !slices.Contains(enumVals, value) {
			errs = append(errs, fmt.Sprintf("%s: value %v not in enum %v", path, value, enumVals))
		}
	}
	if strVal, ok := value.(string); ok {
		if minLen, ok := schema["minLength"].(float64); ok && len(strVal) < int(minLen) {
			errs = append(errs, fmt.Sprintf("%s: length %d < minLength %d", path, len(strVal), int(minLen)))
		}
		if pat, ok := schema["pattern"].(string); ok {
			re := regexp.MustCompile(pat)
			if !re.MatchString(strVal) {
				errs = append(errs, fmt.Sprintf("%s: %q does not match %q", path, strVal, pat))
			}
		}
	}
	if obj, ok := value.(map[string]any); ok {
		if reqs, ok := schema["required"].([]any); ok {
			for _, r := range reqs {
				key := r.(string)
				if _, exists := obj[key]; !exists {
					errs = append(errs, fmt.Sprintf("%s: missing required property %q", path, key))
				}
			}
		}
		if props, ok := schema["properties"].(map[string]any); ok {
			for k, propSchema := range props {
				if v, exists := obj[k]; exists {
					if ps, ok := propSchema.(map[string]any); ok {
						errs = append(errs, validateJSONSchema(ps, v, path+"."+k)...)
					}
				}
			}
		}
	}
	if arr, ok := value.([]any); ok {
		if minItems, ok := schema["minItems"].(float64); ok && len(arr) < int(minItems) {
			errs = append(errs, fmt.Sprintf("%s: len %d < minItems %d", path, len(arr), int(minItems)))
		}
		if itemSchema, ok := schema["items"].(map[string]any); ok {
			for i, item := range arr {
				errs = append(errs, validateJSONSchema(itemSchema, item, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	}
	return errs
}

// T-15-08-1
// FR-103 AC1
func TestDist_ServerJSON_ValidAgainstSchema(t *testing.T) {
	var schema map[string]any
	if err := json.Unmarshal(readRepoFile(t, "spec/dist/testdata/server.schema.json"), &schema); err != nil {
		t.Fatalf("parse server.schema.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(readRepoFile(t, "server.json"), &doc); err != nil {
		t.Fatalf("parse server.json: %v", err)
	}

	if errs := validateJSONSchema(schema, doc, "$"); len(errs) != 0 {
		t.Fatalf("server.json failed schema validation: %v", errs)
	}

	// Negative check: removing packages[0].registryType must fail validation.
	pkgs := doc["packages"].([]any)
	firstPkg := pkgs[0].(map[string]any)
	delete(firstPkg, "registryType")
	if errs := validateJSONSchema(schema, doc, "$"); len(errs) == 0 {
		t.Fatal("schema validator failed to reject server.json missing packages[0].registryType")
	}
}

// T-15-08-2
// FR-103 AC1
func TestDist_ServerJSON_NameFromModulePath(t *testing.T) {
	mf, err := modfile.Parse("go.mod", readRepoFile(t, "go.mod"), nil)
	if err != nil {
		t.Fatalf("parse go.mod: %v", err)
	}
	parts := strings.Split(mf.Module.Mod.Path, "/")
	if len(parts) != 3 || parts[0] != "github.com" {
		t.Fatalf("unexpected module path %q", mf.Module.Mod.Path)
	}
	owner, repo := parts[1], parts[2]
	wantName := fmt.Sprintf("io.github.%s/%s", owner, repo)
	wantRepoURL := fmt.Sprintf("https://github.com/%s/%s", owner, repo)

	var srv struct {
		Name       string `json:"name"`
		Repository struct {
			URL    string `json:"url"`
			Source string `json:"source"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(readRepoFile(t, "server.json"), &srv); err != nil {
		t.Fatalf("parse server.json: %v", err)
	}
	if srv.Name != wantName {
		t.Errorf("server.json name = %q, want %q", srv.Name, wantName)
	}
	if srv.Repository.URL != wantRepoURL {
		t.Errorf("server.json repository.url = %q, want %q", srv.Repository.URL, wantRepoURL)
	}
	if srv.Repository.Source != "github" {
		t.Errorf("server.json repository.source = %q, want github", srv.Repository.Source)
	}
}

// T-15-08-3
// FR-103 AC1
func TestDist_ServerJSON_VersionsConsistent(t *testing.T) {
	var srv struct {
		Version  string `json:"version"`
		Packages []struct {
			RegistryType string `json:"registryType"`
			Identifier   string `json:"identifier"`
			Version      string `json:"version"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(readRepoFile(t, "server.json"), &srv); err != nil {
		t.Fatalf("parse server.json: %v", err)
	}
	var npmPkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(readRepoFile(t, "npm/package.json"), &npmPkg); err != nil {
		t.Fatalf("parse npm/package.json: %v", err)
	}
	var mcpbPkg struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(readRepoFile(t, "mcpb/manifest.json"), &mcpbPkg); err != nil {
		t.Fatalf("parse mcpb/manifest.json: %v", err)
	}
	if srv.Version == "" {
		t.Fatal("server.json version is empty")
	}
	if npmPkg.Version != srv.Version {
		t.Errorf("npm/package.json version = %q, want %q", npmPkg.Version, srv.Version)
	}
	if mcpbPkg.Version != srv.Version {
		t.Errorf("mcpb/manifest.json version = %q, want %q", mcpbPkg.Version, srv.Version)
	}
	for i, p := range srv.Packages {
		if p.RegistryType == "oci" {
			// MCP Registry schema forbids a separate version field on OCI packages;
			// the tag must be embedded in identifier (e.g. image:1.0.3).
			if p.Version != "" {
				t.Errorf("server.json packages[%d] (oci) must not set version field, got %q", i, p.Version)
			}
			wantSuffix := ":" + srv.Version
			if !strings.HasSuffix(p.Identifier, wantSuffix) {
				t.Errorf("server.json packages[%d] (oci) identifier = %q, want suffix %q", i, p.Identifier, wantSuffix)
			}
			continue
		}
		if p.Version != srv.Version {
			t.Errorf("server.json packages[%d] (%s) version = %q, want %q", i, p.RegistryType, p.Version, srv.Version)
		}
	}
}

// T-15-08-4
// FR-103 AC1
func TestDist_RegistryOwnership_NpmAndOCI(t *testing.T) {
	var srv struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(readRepoFile(t, "server.json"), &srv); err != nil {
		t.Fatalf("parse server.json: %v", err)
	}
	var npmPkg struct {
		MCPName string `json:"mcpName"`
	}
	if err := json.Unmarshal(readRepoFile(t, "npm/package.json"), &npmPkg); err != nil {
		t.Fatalf("parse npm/package.json: %v", err)
	}
	if npmPkg.MCPName != srv.Name {
		t.Errorf("npm/package.json mcpName = %q, want %q", npmPkg.MCPName, srv.Name)
	}

	dockerfile := string(readRepoFile(t, "Dockerfile"))
	wantLabel := fmt.Sprintf(`io.modelcontextprotocol.server.name="%s"`, srv.Name)
	if !strings.Contains(dockerfile, wantLabel) {
		t.Errorf("Dockerfile missing literal label %s", wantLabel)
	}
}
