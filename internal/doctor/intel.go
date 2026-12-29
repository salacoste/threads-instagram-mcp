package doctor

import (
	"context"
	"fmt"
	"strings"

	"github.com/salacoste/threads-instagram-mcp/internal/accounts"
	"github.com/salacoste/threads-instagram-mcp/internal/domain"
	"github.com/salacoste/threads-instagram-mcp/internal/intel"
	"github.com/salacoste/threads-instagram-mcp/internal/secrets"
)

// Additive Wave-11 (v1.5.0) diagnostic codes for `doctor --check=intel` (FR-327).
const (
	CodeIntelIGProfileOK          = "intel_ig_profile_ok"
	CodeIntelIGProfileUnsupported = "intel_ig_profile_unsupported"
	CodeIntelAdLibraryOK          = "intel_ad_library_ok"
	CodeIntelAdLibraryMissing     = "intel_ad_library_missing"
	CodeIntelOEmbedOK             = "intel_oembed_ok"
	CodeIntelOEmbedMissing        = "intel_oembed_missing"
)

// IntelCatalogEntries returns the 6 additive CodeInfo entries for Gate 11 registration in codes.go.
func IntelCatalogEntries() []CodeInfo {
	return []CodeInfo{
		{
			Code:        CodeIntelIGProfileOK,
			Check:       "intel",
			Severity:    StatusOK,
			FixTemplate: "no action required",
		},
		{
			Code:        CodeIntelIGProfileUnsupported,
			Check:       "intel",
			Severity:    StatusWarn,
			FixTemplate: "connect an Instagram account via fb_login_page or unified auth profile to enable Business Discovery, hashtag search, and trend radars",
		},
		{
			Code:        CodeIntelAdLibraryOK,
			Check:       "intel",
			Severity:    StatusOK,
			FixTemplate: "no action required",
		},
		{
			Code:        CodeIntelAdLibraryMissing,
			Check:       "intel",
			Severity:    StatusWarn,
			FixTemplate: "run 'threads-instagram-mcp intel ad-library set-token --token-stdin' or connect an Instagram account via fb_login_page/unified",
		},
		{
			Code:        CodeIntelOEmbedOK,
			Check:       "intel",
			Severity:    StatusOK,
			FixTemplate: "no action required",
		},
		{
			Code:        CodeIntelOEmbedMissing,
			Check:       "intel",
			Severity:    StatusWarn,
			FixTemplate: "connect an Instagram or Threads account with Meta oEmbed Read access to enable intel_oembed_lookup enrichment",
		},
	}
}

// IntelEvalInput supplies inputs to EvaluateIntel for `doctor --check=intel`.
type IntelEvalInput struct {
	Accounts          []accounts.Account
	AccountsLoaded    bool
	Vault             *secrets.Vault
	HasAdLibraryToken *bool // optional explicit override when Vault is nil
}

// EvaluateIntel evaluates readiness for official-API intelligence capabilities:
//  1. Instagram discovery profile compatibility (fb_login_page / unified vs ig_login)
//  2. Meta Ad Library token readiness (vault:meta.ad_library_token or fb_login_page/unified account)
//  3. Meta oEmbed Read readiness (connected account with token availability)
func EvaluateIntel(ctx context.Context, in IntelEvalInput) []Check {
	var checks []Check

	// 1. Instagram discovery profile check.
	var (
		igSupported   []string
		igUnsupported []string
		hasIGOrTh     bool
	)
	if in.AccountsLoaded {
		for _, a := range in.Accounts {
			if a.Status == accounts.StatusDisconnected {
				continue
			}
			hasIGOrTh = true
			if strings.EqualFold(strings.TrimSpace(a.Platform), accounts.PlatformInstagram) {
				prof := domain.AuthProfile(a.AuthProfile)
				if prof == domain.AuthFBLoginPage || prof == domain.AuthUnified {
					igSupported = append(igSupported, a.Handle)
				} else {
					igUnsupported = append(igUnsupported, a.Handle)
				}
			}
		}
	}

	if len(igSupported) > 0 {
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusOK,
			Code:    CodeIntelIGProfileOK,
			Message: fmt.Sprintf("Instagram discovery/radar auth profile ready (%d supported account(s))", len(igSupported)),
			Details: map[string]any{
				"supported_accounts":   igSupported,
				"unsupported_accounts": igUnsupported,
			},
		})
	} else {
		msg := "no Instagram fb_login_page or unified account connected for discovery/radars"
		if len(igUnsupported) > 0 {
			msg = fmt.Sprintf("connected Instagram account(s) use ig_login (%s), which does not support Business Discovery or hashtag radars", strings.Join(igUnsupported, ", "))
		}
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusWarn,
			Code:    CodeIntelIGProfileUnsupported,
			Message: msg,
			Hint:    "connect an Instagram account via fb_login_page or unified auth profile",
			Details: map[string]any{
				"unsupported_accounts": igUnsupported,
			},
		})
	}

	// 2. Meta Ad Library token readiness.
	vaultTokenPresent := false
	if in.HasAdLibraryToken != nil {
		vaultTokenPresent = *in.HasAdLibraryToken
	} else if in.Vault != nil {
		vaultTokenPresent = intel.HasVaultAdLibraryToken(ctx, in.Vault)
	}

	if vaultTokenPresent || len(igSupported) > 0 {
		source := "account"
		if vaultTokenPresent {
			source = "vault"
		}
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusOK,
			Code:    CodeIntelAdLibraryOK,
			Message: fmt.Sprintf("Meta Ad Library credentials ready (source=%s)", source),
			Details: map[string]any{
				"source":      source,
				"vault_token": vaultTokenPresent,
			},
		})
	} else {
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusWarn,
			Code:    CodeIntelAdLibraryMissing,
			Message: "Meta Ad Library token not configured",
			Hint:    "run 'threads-instagram-mcp intel ad-library set-token --token-stdin' or connect an Instagram fb_login_page/unified account",
		})
	}

	// 3. Meta oEmbed readiness.
	if hasIGOrTh {
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusOK,
			Code:    CodeIntelOEmbedOK,
			Message: "Meta oEmbed lookup has a connected account token available",
		})
	} else {
		checks = append(checks, Check{
			Name:    "intel",
			Status:  StatusWarn,
			Code:    CodeIntelOEmbedMissing,
			Message: "no connected Instagram or Threads account available for Meta oEmbed lookup",
			Hint:    "connect an Instagram or Threads account with Meta oEmbed Read access",
		})
	}

	return checks
}

// CheckIntel runs the Wave-11 `intel` doctor check using Runner's configured DB/KEK.
func (r *Runner) CheckIntel(ctx context.Context, accts []accounts.Account, loaded bool) []Check {
	var vault *secrets.Vault
	if r.deps.DB != nil && r.deps.KEK != nil {
		vault = secrets.NewVault(r.deps.DB, secrets.NewEnvelope(r.deps.KEK), r.deps.Clock)
	}
	return EvaluateIntel(ctx, IntelEvalInput{
		Accounts:       accts,
		AccountsLoaded: loaded,
		Vault:          vault,
	})
}
