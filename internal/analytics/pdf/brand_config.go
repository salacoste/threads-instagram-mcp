package pdf

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/go-pdf/fpdf"
	"gopkg.in/yaml.v3"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

const (
	// MediaKitConfigFilename is the persisted brand defaults filename inside <config_dir>.
	MediaKitConfigFilename = "media-kit.yaml"
	// MaxBrandConfigBytes caps media-kit.yaml at 256 KiB.
	MaxBrandConfigBytes = 256 << 10
	// MaxFontOverrideBytes is the 12 MiB cap on local custom .ttf font overrides.
	MaxFontOverrideBytes = 12 << 20
)

type rawBrandConfigYAML struct {
	AccentHex        string     `yaml:"accent_hex"`
	Tagline          string     `yaml:"tagline"`
	ContactEmail     string     `yaml:"contact_email"`
	WebsiteURL       string     `yaml:"website_url"`
	LogoPath         string     `yaml:"logo_path"`
	PageSize         string     `yaml:"page_size"`
	FontOverridePath string     `yaml:"font_override_path"`
	FontPath         string     `yaml:"font_path"`
	RateCard         []RateItem `yaml:"rate_card"`
}

// LoadBrandConfig loads optional default BrandOptions from <configDir>/media-kit.yaml.
// When configDir is empty or the file does not exist, it returns zero BrandOptions and nil error.
// Unknown YAML fields are rejected. When remoteMode is true, local filesystem paths
// (logo_path, font_override_path) are hard-blocked (NFR-29-2).
func LoadBrandConfig(configDir string, remoteMode bool) (BrandOptions, error) {
	dir := strings.TrimSpace(configDir)
	if dir == "" {
		return BrandOptions{}, nil
	}
	cfgPath := filepath.Join(dir, MediaKitConfigFilename)

	fi, err := os.Stat(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			return BrandOptions{}, nil
		}
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("unable to stat %s: %v", MediaKitConfigFilename, err))
	}
	if fi.IsDir() || !fi.Mode().IsRegular() {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("%s must be a regular file", MediaKitConfigFilename))
	}
	if fi.Size() > MaxBrandConfigBytes {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("%s size %d exceeds maximum %d bytes", MediaKitConfigFilename, fi.Size(), MaxBrandConfigBytes))
	}

	// #nosec G304 -- cfgPath is <configDir>/media-kit.yaml validated as a regular file.
	f, err := os.Open(cfgPath)
	if err != nil {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("unable to open %s: %v", MediaKitConfigFilename, err))
	}
	defer func() { _ = f.Close() }()

	raw, err := io.ReadAll(io.LimitReader(f, MaxBrandConfigBytes+1))
	if err != nil {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("unable to read %s: %v", MediaKitConfigFilename, err))
	}
	if int64(len(raw)) > MaxBrandConfigBytes {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("%s exceeds maximum %d bytes", MediaKitConfigFilename, MaxBrandConfigBytes))
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return BrandOptions{}, nil
	}

	var parsed rawBrandConfigYAML
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&parsed); err != nil && !errors.Is(err, io.EOF) {
		return BrandOptions{}, errs.InvalidArgument("media_kit_config", fmt.Sprintf("invalid %s: %v", MediaKitConfigFilename, err))
	}

	fontOverride := strings.TrimSpace(parsed.FontOverridePath)
	fontAlias := strings.TrimSpace(parsed.FontPath)
	if fontOverride != "" && fontAlias != "" && fontOverride != fontAlias {
		return BrandOptions{}, errs.InvalidArgument("brand.font_override_path", "specify either font_override_path or font_path, not conflicting values")
	}
	if fontOverride == "" {
		fontOverride = fontAlias
	}

	opts := BrandOptions{
		AccentHex:        strings.TrimSpace(parsed.AccentHex),
		Tagline:          strings.TrimSpace(parsed.Tagline),
		ContactEmail:     strings.TrimSpace(parsed.ContactEmail),
		WebsiteURL:       strings.TrimSpace(parsed.WebsiteURL),
		LogoPath:         strings.TrimSpace(parsed.LogoPath),
		PageSize:         strings.TrimSpace(parsed.PageSize),
		FontOverridePath: fontOverride,
		RateCard:         parsed.RateCard,
	}

	if err := validateBrandOptions(opts, remoteMode); err != nil {
		return BrandOptions{}, err
	}
	return opts, nil
}

// MergeBrandOptions merges persisted defaults with per-call overrides.
// Any non-empty field in override takes precedence over defaults.
func MergeBrandOptions(defaults, override BrandOptions) BrandOptions {
	merged := defaults
	if len(defaults.RateCard) > 0 {
		merged.RateCard = slices.Clone(defaults.RateCard)
	}
	if len(defaults.LogoJPEG) > 0 {
		merged.LogoJPEG = slices.Clone(defaults.LogoJPEG)
	}

	if strings.TrimSpace(override.AccentHex) != "" {
		merged.AccentHex = strings.TrimSpace(override.AccentHex)
	}
	if strings.TrimSpace(override.Tagline) != "" {
		merged.Tagline = strings.TrimSpace(override.Tagline)
	}
	if strings.TrimSpace(override.ContactEmail) != "" {
		merged.ContactEmail = strings.TrimSpace(override.ContactEmail)
	}
	if strings.TrimSpace(override.WebsiteURL) != "" {
		merged.WebsiteURL = strings.TrimSpace(override.WebsiteURL)
	}
	if strings.TrimSpace(override.LogoPath) != "" {
		merged.LogoPath = strings.TrimSpace(override.LogoPath)
	}
	if len(override.LogoJPEG) > 0 {
		merged.LogoJPEG = slices.Clone(override.LogoJPEG)
	}
	if strings.TrimSpace(override.PageSize) != "" {
		merged.PageSize = strings.TrimSpace(override.PageSize)
	}
	if strings.TrimSpace(override.FontOverridePath) != "" {
		merged.FontOverridePath = strings.TrimSpace(override.FontOverridePath)
	}
	if len(override.RateCard) > 0 {
		merged.RateCard = slices.Clone(override.RateCard)
	}
	return merged
}

// LoadFontOverrideBytes validates and reads a local .ttf font override file
// (regular file, <= 12 MiB, TrueType header). Hard-blocked in remote mode (NFR-29-2).
func LoadFontOverrideBytes(fontPath string, remoteMode bool) ([]byte, error) {
	if remoteMode {
		return nil, errs.InvalidArgument("brand.font_override_path", "local font override paths are not allowed in remote mode")
	}
	clean := strings.TrimSpace(fontPath)
	if clean == "" {
		return nil, errs.InvalidArgument("brand.font_override_path", "font_override_path is required")
	}
	if strings.ContainsRune(clean, '\x00') {
		return nil, errs.InvalidArgument("brand.font_override_path", "font_override_path contains invalid NUL byte")
	}
	if !strings.EqualFold(filepath.Ext(clean), ".ttf") {
		return nil, errs.InvalidArgument("brand.font_override_path", "font_override_path must point to a .ttf TrueType font file")
	}

	abs, err := filepath.Abs(clean)
	if err != nil {
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("invalid font_override_path: %v", err))
	}
	fi, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, errs.New(errs.CodeNotFound, "font override file not found")
		}
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("unable to stat font override file: %v", err))
	}
	if fi.IsDir() || !fi.Mode().IsRegular() {
		return nil, errs.InvalidArgument("brand.font_override_path", "font_override_path must be a regular file")
	}
	if fi.Size() <= 0 {
		return nil, errs.InvalidArgument("brand.font_override_path", "font override file is empty")
	}
	if fi.Size() > MaxFontOverrideBytes {
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("font override file size %d exceeds maximum %d bytes (12 MiB)", fi.Size(), MaxFontOverrideBytes))
	}

	// #nosec G304 -- abs is validated as a local regular .ttf file <= 12 MiB in non-remote mode.
	f, err := os.Open(abs)
	if err != nil {
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("unable to open font override file: %v", err))
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, MaxFontOverrideBytes+1))
	if err != nil {
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("unable to read font override file: %v", err))
	}
	if int64(len(data)) > MaxFontOverrideBytes {
		return nil, errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("font override file exceeds maximum %d bytes (12 MiB)", MaxFontOverrideBytes))
	}
	if !isTrueTypeHeader(data) {
		return nil, errs.InvalidArgument("brand.font_override_path", "font override file is not a valid TrueType (.ttf) font")
	}
	return data, nil
}

// ApplyFontOverride registers custom TrueType font bytes onto an fpdf.Fpdf document
// for both regular ("") and bold ("B") styles under the given family name.
func ApplyFontOverride(doc *fpdf.Fpdf, family string, ttfBytes []byte) error {
	if doc == nil {
		return errs.InvalidArgument("doc", "fpdf document is required")
	}
	if strings.TrimSpace(family) == "" {
		family = fontFamily
	}
	if !isTrueTypeHeader(ttfBytes) {
		return errs.InvalidArgument("brand.font_override_path", "font bytes are not a valid TrueType (.ttf) font")
	}
	doc.AddUTF8FontFromBytes(family, "", ttfBytes)
	doc.AddUTF8FontFromBytes(family, "B", ttfBytes)
	if doc.Err() {
		return errs.InvalidArgument("brand.font_override_path", fmt.Sprintf("unable to register TrueType font override: %v", doc.Error()))
	}
	return nil
}

func validateBrandOptions(opts BrandOptions, remoteMode bool) error {
	if opts.AccentHex != "" {
		if _, _, _, ok := ParseAccentHex(opts.AccentHex); !ok {
			return errs.InvalidArgument("brand.accent_hex", "accent_hex must be a #RRGGBB hex color")
		}
	}
	if opts.PageSize != "" {
		switch strings.ToLower(opts.PageSize) {
		case "a4", "letter":
		default:
			return errs.InvalidArgument("brand.page_size", "page_size must be A4 or Letter")
		}
	}
	if opts.WebsiteURL != "" {
		if _, ok := ValidateHTTPSURL(opts.WebsiteURL); !ok {
			return errs.InvalidArgument("brand.website_url", "website_url must be a valid https:// URL")
		}
	}
	if len(opts.RateCard) > MaxRateCardItems {
		return errs.InvalidArgument("brand.rate_card", fmt.Sprintf("rate_card supports at most %d items", MaxRateCardItems))
	}
	for i, item := range opts.RateCard {
		if strings.TrimSpace(item.Deliverable) == "" || strings.TrimSpace(item.Price) == "" {
			return errs.InvalidArgument("brand.rate_card", fmt.Sprintf("rate_card[%d] requires non-empty deliverable and price", i))
		}
	}
	if remoteMode {
		if opts.LogoPath != "" {
			return errs.InvalidArgument("brand.logo_path", "local logo paths are not allowed in remote mode")
		}
		if opts.FontOverridePath != "" {
			return errs.InvalidArgument("brand.font_override_path", "local font override paths are not allowed in remote mode")
		}
	}
	return nil
}

func isTrueTypeHeader(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	// Standard TrueType SFNT: 0x00010000 or Apple TrueType "true".
	return (data[0] == 0x00 && data[1] == 0x01 && data[2] == 0x00 && data[3] == 0x00) ||
		(data[0] == 't' && data[1] == 'r' && data[2] == 'u' && data[3] == 'e')
}
