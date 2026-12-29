package pdf

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-pdf/fpdf"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

func TestLoadBrandConfig_MissingFileReturnsEmptyDefaults(t *testing.T) {
	dir := t.TempDir()
	got, err := LoadBrandConfig(dir, false)
	if err != nil {
		t.Fatalf("LoadBrandConfig(missing): %v", err)
	}
	if got.AccentHex != "" || got.Tagline != "" || got.FontOverridePath != "" || len(got.RateCard) != 0 {
		t.Fatalf("expected zero defaults, got %+v", got)
	}
}

func TestLoadBrandConfig_YAMLParseAndMergePrecedence(t *testing.T) {
	dir := t.TempDir()
	yamlDoc := `
accent_hex: "#1E293B"
tagline: "Agency Default Tagline"
contact_email: "agency@example.com"
website_url: "https://agency.example.com"
page_size: "Letter"
font_override_path: "/tmp/custom.ttf"
rate_card:
  - deliverable: "IG Reel"
    price: "$2,000"
    notes: "30d usage"
`
	if err := os.WriteFile(filepath.Join(dir, MediaKitConfigFilename), []byte(yamlDoc), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	defaults, err := LoadBrandConfig(dir, false)
	if err != nil {
		t.Fatalf("LoadBrandConfig: %v", err)
	}
	if defaults.AccentHex != "#1E293B" || defaults.PageSize != "Letter" || defaults.FontOverridePath != "/tmp/custom.ttf" {
		t.Fatalf("unexpected parsed defaults: %+v", defaults)
	}
	if len(defaults.RateCard) != 1 || defaults.RateCard[0].Price != "$2,000" {
		t.Fatalf("unexpected rate card: %+v", defaults.RateCard)
	}

	// Per-call override takes precedence while preserving unset defaults.
	merged := MergeBrandOptions(defaults, BrandOptions{
		AccentHex: "#E1306C",
		Tagline:   "Campaign Override Tagline",
	})
	if merged.AccentHex != "#E1306C" {
		t.Errorf("AccentHex = %q, want #E1306C", merged.AccentHex)
	}
	if merged.Tagline != "Campaign Override Tagline" {
		t.Errorf("Tagline = %q, want Campaign Override Tagline", merged.Tagline)
	}
	if merged.ContactEmail != "agency@example.com" {
		t.Errorf("ContactEmail = %q, want agency@example.com", merged.ContactEmail)
	}
	if merged.PageSize != "Letter" {
		t.Errorf("PageSize = %q, want Letter", merged.PageSize)
	}
	if merged.FontOverridePath != "/tmp/custom.ttf" {
		t.Errorf("FontOverridePath = %q, want /tmp/custom.ttf", merged.FontOverridePath)
	}
	if len(merged.RateCard) != 1 || merged.RateCard[0].Deliverable != "IG Reel" {
		t.Errorf("RateCard not preserved: %+v", merged.RateCard)
	}
}

func TestLoadBrandConfig_RemoteModeRejectsFontOverridePath(t *testing.T) {
	dir := t.TempDir()
	yamlDoc := `
accent_hex: "#0F172A"
font_override_path: "/tmp/custom.ttf"
`
	if err := os.WriteFile(filepath.Join(dir, MediaKitConfigFilename), []byte(yamlDoc), 0o600); err != nil {
		t.Fatalf("write yaml: %v", err)
	}

	_, err := LoadBrandConfig(dir, true)
	e, ok := errs.As(err)
	if !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument in remote mode, got %v", err)
	}
}

func TestLoadFontOverrideBytes_ValidationAndApply(t *testing.T) {
	regFont, _, err := loadEmbeddedFonts()
	if err != nil {
		t.Fatalf("loadEmbeddedFonts: %v", err)
	}

	dir := t.TempDir()
	validTTF := filepath.Join(dir, "custom.ttf")
	if err := os.WriteFile(validTTF, regFont, 0o600); err != nil {
		t.Fatalf("write valid ttf: %v", err)
	}

	// Happy path in local mode.
	loaded, err := LoadFontOverrideBytes(validTTF, false)
	if err != nil {
		t.Fatalf("LoadFontOverrideBytes(valid): %v", err)
	}
	if len(loaded) != len(regFont) {
		t.Fatalf("loaded len = %d, want %d", len(loaded), len(regFont))
	}

	// Register into fpdf.Fpdf cleanly.
	doc := fpdf.New("P", "mm", "A4", "")
	if err := ApplyFontOverride(doc, "CustomBrand", loaded); err != nil {
		t.Fatalf("ApplyFontOverride: %v", err)
	}

	// Remote mode hard-blocked.
	if _, err := LoadFontOverrideBytes(validTTF, true); err == nil {
		t.Fatal("expected remote mode rejection")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument in remote mode, got %v", err)
	}

	// Non-.ttf extension rejected.
	otfPath := filepath.Join(dir, "custom.otf")
	if err := os.WriteFile(otfPath, regFont, 0o600); err != nil {
		t.Fatalf("write otf: %v", err)
	}
	if _, err := LoadFontOverrideBytes(otfPath, false); err == nil {
		t.Fatal("expected non-.ttf rejection")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument for non-.ttf, got %v", err)
	}

	// > 12 MiB font rejected.
	hugeTTF := filepath.Join(dir, "huge.ttf")
	f, err := os.Create(hugeTTF)
	if err != nil {
		t.Fatalf("create huge.ttf: %v", err)
	}
	if err := f.Truncate(MaxFontOverrideBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("truncate huge.ttf: %v", err)
	}
	_ = f.Close()
	if _, err := LoadFontOverrideBytes(hugeTTF, false); err == nil {
		t.Fatal("expected > 12 MiB rejection")
	} else if e, ok := errs.As(err); !ok || e.Code != errs.CodeInvalidArgument {
		t.Fatalf("expected CodeInvalidArgument for >12 MiB font, got %v", err)
	}
}
