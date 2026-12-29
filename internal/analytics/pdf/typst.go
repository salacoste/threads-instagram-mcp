package pdf

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

//go:embed templates/media_kit.typ
var embeddedTypstTemplate []byte

const (
	typstCompileTimeout = 30 * time.Second
	typstCmdWaitDelay   = 5 * time.Second
	maxTypstOutputBytes = 64 << 10 // 64 KiB cap on stdout/stderr
	maxTypstPDFBytes    = 32 << 20 // 32 MiB cap on compiled PDF
	typstJobDirPrefix   = "timcp-typst-"
)

// TypstConfig configures the opt-in external Typst PDF renderer (--pdf-renderer=typst).
type TypstConfig struct {
	TypstPath string // optional explicit absolute path to typst; empty = PATH lookup
	Mode      string // "local" | "daemon" | "remote" (remote is hard-blocked)
	WorkDir   string // optional base directory for 0700 temp job dirs; defaults to os.TempDir()
}

type typstRunner interface {
	Run(ctx context.Context, bin, dir string, args []string) (stdout, stderr []byte, err error)
}

type execTypstRunner struct{}

func (execTypstRunner) Run(ctx context.Context, bin, dir string, args []string) ([]byte, []byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// #nosec G204 -- bin is validated as an absolute regular executable path and args are static Go arrays (zero shell).
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.Stdin = nil
	configureTypstProcessGroup(cmd)
	cmd.WaitDelay = typstCmdWaitDelay

	var stdoutBuf, stderrBuf bytes.Buffer
	cmd.Stdout = &cappedWriter{w: &stdoutBuf, max: maxTypstOutputBytes}
	cmd.Stderr = &cappedWriter{w: &stderrBuf, max: maxTypstOutputBytes}

	err := cmd.Run()
	if err != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return stdoutBuf.Bytes(), stderrBuf.Bytes(), context.DeadlineExceeded
	}
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return stdoutBuf.Bytes(), stderrBuf.Bytes(), context.Canceled
	}
	return stdoutBuf.Bytes(), stderrBuf.Bytes(), err
}

type cappedWriter struct {
	w   io.Writer
	n   int64
	max int64
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.n >= c.max {
		return len(p), nil
	}
	rem := c.max - c.n
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return len(p), err
}

// TypstRenderer implements Renderer using an external Typst binary in local/daemon mode.
// Untrusted Meta content is serialized strictly to data.json and loaded via json("data.json")
// inside the embedded static template, preventing template code injection (NFR-36-3).
type TypstRenderer struct {
	cfg    TypstConfig
	runner typstRunner
	look   func(string) (string, error)
	stat   func(string) (os.FileInfo, error)
}

// NewTypstRenderer creates a TypstRenderer configured with cfg.
func NewTypstRenderer(cfg TypstConfig) *TypstRenderer {
	return &TypstRenderer{
		cfg:    cfg,
		runner: execTypstRunner{},
		look:   exec.LookPath,
		stat:   os.Stat,
	}
}

// Name returns "typst".
func (*TypstRenderer) Name() string { return "typst" }

type typstDataPayload struct {
	Brand typstBrandPayload `json:"brand"`
	Kit   typstKitPayload   `json:"kit"`
	KPIs  []typstKPI        `json:"kpis"`
}

type typstBrandPayload struct {
	AccentHex    string     `json:"accent_hex"`
	HeaderFgHex  string     `json:"header_fg_hex"`
	Tagline      string     `json:"tagline"`
	ContactEmail string     `json:"contact_email"`
	WebsiteURL   string     `json:"website_url"`
	PageSize     string     `json:"page_size"`
	LogoFile     string     `json:"logo_file"`
	RateCard     []RateItem `json:"rate_card"`
}

type typstKitPayload struct {
	Title       string              `json:"title"`
	CreatorName string              `json:"creator_name"`
	GeneratedAt string              `json:"generated_at"`
	Accounts    []typstAccountRow   `json:"accounts"`
	TopPosts    []typstTopPostEntry `json:"top_posts"`
}

type typstKPI struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

type typstAccountRow struct {
	Platform  string `json:"platform"`
	Username  string `json:"username"`
	Followers string `json:"followers"`
	Posts     string `json:"posts"`
	Eng30d    string `json:"eng_30d"`
	Eng90d    string `json:"eng_90d"`
}

type typstTopPostEntry struct {
	MetaLine  string `json:"meta_line"`
	Permalink string `json:"permalink"`
	Caption   string `json:"caption"`
	ThumbFile string `json:"thumb_file"`
}

// Render compiles the Media Kit via `typst compile --root <jobDir> template.typ out.pdf`
// inside a confined 0700 temporary directory and writes the resulting PDF bytes to w.
// Hard-blocked in --mode=remote.
func (t *TypstRenderer) Render(ctx context.Context, in RenderInput, w io.Writer) (RenderMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return RenderMeta{}, ctx.Err()
	}
	if w == nil {
		return RenderMeta{}, errs.InvalidArgument("writer", "output writer is required")
	}
	if strings.EqualFold(strings.TrimSpace(t.cfg.Mode), "remote") {
		return RenderMeta{}, errs.InvalidArgument("pdf_renderer", "typst PDF renderer is not allowed in remote mode")
	}

	ar, ag, ab, ok := ParseAccentHex(in.Brand.AccentHex)
	if !ok {
		return RenderMeta{}, errs.InvalidArgument("brand.accent_hex", "accent_hex must be a #RRGGBB hex color")
	}
	accentHex := fmt.Sprintf("#%02X%02X%02X", ar, ag, ab)
	fgR, fgG, fgB := ContrastForeground(ar, ag, ab)
	headerFgHex := fmt.Sprintf("#%02X%02X%02X", fgR, fgG, fgB)

	pageSize := "A4"
	switch strings.ToLower(strings.TrimSpace(in.Brand.PageSize)) {
	case "", "a4":
		pageSize = "A4"
	case "letter":
		pageSize = "Letter"
	default:
		return RenderMeta{}, errs.InvalidArgument("brand.page_size", "page_size must be A4 or Letter")
	}

	typstBin, err := t.resolveBinary()
	if err != nil {
		return RenderMeta{}, err
	}

	baseWorkDir := strings.TrimSpace(t.cfg.WorkDir)
	if baseWorkDir == "" {
		baseWorkDir = os.TempDir()
	}
	if err := os.MkdirAll(baseWorkDir, 0o700); err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create typst workdir: %v", err))
	}
	jobDir, err := os.MkdirTemp(baseWorkDir, typstJobDirPrefix+"*")
	if err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to create typst job dir: %v", err))
	}
	defer func() { _ = os.RemoveAll(jobDir) }()

	payload, err := buildTypstPayload(in, jobDir, accentHex, headerFgHex, pageSize)
	if err != nil {
		return RenderMeta{}, err
	}

	dataJSON, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to serialize typst data.json: %v", err))
	}
	if err := os.WriteFile(filepath.Join(jobDir, "data.json"), dataJSON, 0o600); err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to write typst data.json: %v", err))
	}
	if err := os.WriteFile(filepath.Join(jobDir, "template.typ"), embeddedTypstTemplate, 0o600); err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to write typst template.typ: %v", err))
	}

	runCtx, cancel := context.WithTimeout(ctx, typstCompileTimeout)
	defer cancel()

	args := []string{"compile", "--root", jobDir, "template.typ", "out.pdf"}
	_, stderr, runErr := t.runner.Run(runCtx, typstBin, jobDir, args)
	if runErr != nil {
		return RenderMeta{}, errs.New(
			errs.CodeInternal,
			fmt.Sprintf("typst compile failed: %s (%v)", strings.TrimSpace(string(stderr)), runErr),
		)
	}

	root, err := os.OpenRoot(jobDir)
	if err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to open typst job root: %v", err))
	}
	defer func() { _ = root.Close() }()

	outFile, err := root.Open("out.pdf")
	if err != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("typst compile produced no out.pdf: %v", err))
	}
	pdfBytes, rErr := io.ReadAll(io.LimitReader(outFile, maxTypstPDFBytes+1))
	_ = outFile.Close()
	if rErr != nil {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to read typst out.pdf: %v", rErr))
	}
	if int64(len(pdfBytes)) > maxTypstPDFBytes {
		return RenderMeta{}, errs.New(errs.CodeInternal, fmt.Sprintf("typst out.pdf exceeds maximum %d bytes", maxTypstPDFBytes))
	}
	if !bytes.HasPrefix(pdfBytes, []byte("%PDF-")) {
		return RenderMeta{}, errs.New(errs.CodeInternal, "typst output is not a valid PDF document")
	}

	if _, err := w.Write(pdfBytes); err != nil {
		return RenderMeta{}, err
	}

	sum := sha256.Sum256(pdfBytes)
	pages := countPDFPages(pdfBytes)
	return RenderMeta{
		Pages:  pages,
		Bytes:  len(pdfBytes),
		SHA256: hex.EncodeToString(sum[:]),
	}, nil
}

func (t *TypstRenderer) resolveBinary() (string, error) {
	explicit := strings.TrimSpace(t.cfg.TypstPath)
	if explicit != "" {
		if !filepath.IsAbs(explicit) {
			return "", errs.InvalidArgument("typst_path", "typst_path must be an absolute path")
		}
		if !t.isRegularExecutable(explicit) {
			return "", errs.New(errs.CodeUnavailable, fmt.Sprintf("typst binary at %q is not a regular executable", explicit))
		}
		return filepath.Clean(explicit), nil
	}

	found, err := t.look("typst")
	if err != nil || strings.TrimSpace(found) == "" || !filepath.IsAbs(found) || !t.isRegularExecutable(found) {
		return "", errs.New(errs.CodeUnavailable, "typst binary not found in PATH (install typst or set --typst-path)")
	}
	return filepath.Clean(found), nil
}

func (t *TypstRenderer) isRegularExecutable(p string) bool {
	fi, err := t.stat(p)
	if err != nil || fi == nil || fi.IsDir() || !fi.Mode().IsRegular() {
		return false
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
		return false
	}
	return true
}

func buildTypstPayload(in RenderInput, jobDir, accentHex, headerFgHex, pageSize string) (typstDataPayload, error) {
	logoFile := ""
	if len(in.Brand.LogoJPEG) > 0 {
		logoFile = "logo.jpg"
		if err := os.WriteFile(filepath.Join(jobDir, logoFile), in.Brand.LogoJPEG, 0o600); err != nil {
			return typstDataPayload{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to write typst logo asset: %v", err))
		}
	}

	webURL, _ := ValidateHTTPSURL(in.Brand.WebsiteURL)
	rateLimit := min(len(in.Brand.RateCard), MaxRateCardItems)
	rateCard := make([]RateItem, 0, rateLimit)
	for i := range rateLimit {
		it := in.Brand.RateCard[i]
		rateCard = append(rateCard, RateItem{
			Deliverable: SanitizePDFText(it.Deliverable, 64),
			Price:       SanitizePDFText(it.Price, 24),
			Notes:       SanitizePDFText(it.Notes, 56),
		})
	}

	accounts := make([]typstAccountRow, 0, len(in.Kit.Accounts))
	for _, a := range in.Kit.Accounts {
		accounts = append(accounts, typstAccountRow{
			Platform:  SanitizePDFText(a.Platform, 20),
			Username:  SanitizePDFText(a.Username, 36),
			Followers: formatInt(a.FollowersCount),
			Posts:     formatInt(a.MediaCount),
			Eng30d:    fmt.Sprintf("%.2f%%", a.AvgEngagementRate30d*100),
			Eng90d:    fmt.Sprintf("%.2f%%", a.AvgEngagementRate90d*100),
		})
	}

	postLimit := min(len(in.Kit.TopPosts), 5)
	topPosts := make([]typstTopPostEntry, 0, postLimit)
	for i := range postLimit {
		p := in.Kit.TopPosts[i]
		thumbFile := ""
		if tb, ok := in.Thumbnails[p.ID]; ok && len(tb) > 0 {
			thumbFile = fmt.Sprintf("thumb_%d.jpg", i)
			if err := os.WriteFile(filepath.Join(jobDir, thumbFile), tb, 0o600); err != nil {
				return typstDataPayload{}, errs.New(errs.CodeInternal, fmt.Sprintf("unable to write typst thumbnail asset: %v", err))
			}
		}
		linkURL, _ := ValidateHTTPSURL(p.Permalink)
		caption := SanitizePDFText(p.Caption, 180)
		if caption == "" {
			caption = "(no caption)"
		}
		topPosts = append(topPosts, typstTopPostEntry{
			MetaLine: fmt.Sprintf("#%d %s • %s | Views/Reach: %s | Interactions: %s | Eng: %.2f%%",
				i+1,
				strings.ToUpper(SanitizePDFText(p.Platform, 16)),
				SanitizePDFText(p.Format, 16),
				formatInt(p.ViewsOrReach),
				formatInt(p.Interactions),
				p.EngagementRate*100,
			),
			Permalink: linkURL,
			Caption:   caption,
			ThumbFile: thumbFile,
		})
	}

	avg30, avg90 := computeCombinedEngagement(in.Kit.Accounts)
	kpis := []typstKPI{
		{Label: "Combined Followers", Value: formatInt(in.Kit.TotalFollowers)},
		{Label: "Total Posts", Value: formatInt(in.Kit.TotalMediaCount)},
		{Label: "30d Avg Engagement", Value: fmt.Sprintf("%.2f%%", avg30*100)},
		{Label: "90d Avg Engagement", Value: fmt.Sprintf("%.2f%%", avg90*100)},
	}

	return typstDataPayload{
		Brand: typstBrandPayload{
			AccentHex:    accentHex,
			HeaderFgHex:  headerFgHex,
			Tagline:      SanitizePDFText(in.Brand.Tagline, 140),
			ContactEmail: SanitizePDFText(in.Brand.ContactEmail, 120),
			WebsiteURL:   webURL,
			PageSize:     pageSize,
			LogoFile:     logoFile,
			RateCard:     rateCard,
		},
		Kit: typstKitPayload{
			Title:       SanitizePDFText(mediaKitTitle(in.Kit.CreatorName), 120),
			CreatorName: SanitizePDFText(in.Kit.CreatorName, 80),
			GeneratedAt: SanitizePDFText(in.Kit.GeneratedAt, 40),
			Accounts:    accounts,
			TopPosts:    topPosts,
		},
		KPIs: kpis,
	}, nil
}

func countPDFPages(pdfBytes []byte) int {
	// Count /Type /Page (excluding /Type /Pages) as a lightweight fallback metric.
	count := 0
	needle := []byte("/Type /Page")
	idx := 0
	for {
		pos := bytes.Index(pdfBytes[idx:], needle)
		if pos < 0 {
			break
		}
		abs := idx + pos + len(needle)
		if abs >= len(pdfBytes) || pdfBytes[abs] != 's' {
			count++
		}
		idx = abs
	}
	if count == 0 {
		return 1
	}
	return count
}
