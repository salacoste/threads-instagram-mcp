package instagram

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

const (
	scopeBusinessManagement = "business_management"
	maxDiscoveryPages       = 50
)

// PageDiscoveryWarning records a non-fatal page discovery condition, such as a
// Facebook Page returned without a page access token (STORY-24-05, FR-220).
type PageDiscoveryWarning struct {
	Code     string `json:"code"`
	PageID   string `json:"page_id,omitempty"`
	PageName string `json:"page_name,omitempty"`
	Source   string `json:"source,omitempty"`
	Message  string `json:"message"`
}

// PageDiscoveryResult holds deduplicated Instagram accounts discovered across
// /me/accounts and Business Manager pages, along with structured discovery warnings.
type PageDiscoveryResult struct {
	Accounts []AccountRef
	Warnings []PageDiscoveryWarning
}

// BusinessPageDiscoverer is optionally implemented by Instagram clients that support
// paginated Business Manager discovery when business_management is granted.
type BusinessPageDiscoverer interface {
	DiscoverPageAccounts(ctx context.Context, grantedScopes []string) (PageDiscoveryResult, error)
}

type rawPageNode struct {
	ID                       string `json:"id"`
	Name                     string `json:"name,omitempty"`
	AccessToken              string `json:"access_token,omitempty"`
	InstagramBusinessAccount *struct {
		ID string `json:"id"`
	} `json:"instagram_business_account,omitempty"`
}

type rawPagesList struct {
	Data   []rawPageNode `json:"data"`
	Paging *rawPaging    `json:"paging,omitempty"`
}

type rawBusinessNode struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

type rawBusinessesList struct {
	Data   []rawBusinessNode `json:"data"`
	Paging *rawPaging        `json:"paging,omitempty"`
}

type discoveredPageCandidate struct {
	page   rawPageNode
	source string
}

// DiscoverPageAccounts paginates /me/accounts and, when business_management is present in
// grantedScopes, paginates /me/businesses -> /{biz}/owned_pages and /{biz}/client_pages.
// Results are merged and deduplicated by ig_user_id. Pages missing a page access token
// produce structured PageDiscoveryWarning entries rather than being silently dropped.
// When business_management is absent, Business Manager discovery degrades silently.
func (c *HTTPClient) DiscoverPageAccounts(ctx context.Context, grantedScopes []string) (PageDiscoveryResult, error) {
	var candidates []discoveredPageCandidate

	mePages, err := c.listPagesPaginated(ctx, "me/accounts")
	if err != nil {
		return PageDiscoveryResult{}, err
	}
	for _, p := range mePages {
		candidates = append(candidates, discoveredPageCandidate{page: p, source: "me/accounts"})
	}

	if hasScope(grantedScopes, scopeBusinessManagement) {
		bizs, err := c.listBusinessesPaginated(ctx)
		if err != nil {
			return PageDiscoveryResult{}, err
		}
		for _, biz := range bizs {
			bizID := strings.TrimSpace(biz.ID)
			if bizID == "" {
				continue
			}
			owned, err := c.listPagesPaginated(ctx, bizID+"/owned_pages")
			if err != nil {
				return PageDiscoveryResult{}, err
			}
			for _, p := range owned {
				candidates = append(candidates, discoveredPageCandidate{page: p, source: "owned_pages"})
			}

			clientPages, err := c.listPagesPaginated(ctx, bizID+"/client_pages")
			if err != nil {
				return PageDiscoveryResult{}, err
			}
			for _, p := range clientPages {
				candidates = append(candidates, discoveredPageCandidate{page: p, source: "client_pages"})
			}
		}
	}

	hasPageToken := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		pid := strings.TrimSpace(cand.page.ID)
		if pid == "" {
			continue
		}
		if strings.TrimSpace(cand.page.AccessToken) != "" {
			hasPageToken[pid] = true
		}
	}

	var (
		out        = make([]AccountRef, 0, len(candidates))
		warnings   []PageDiscoveryWarning
		seenIG     = make(map[string]struct{}, len(candidates))
		warnedPage = make(map[string]bool)
	)

	for _, cand := range candidates {
		pid := strings.TrimSpace(cand.page.ID)
		if pid == "" {
			continue
		}
		missingToken := strings.TrimSpace(cand.page.AccessToken) == "" && !hasPageToken[pid]
		if missingToken && !warnedPage[pid] {
			warnedPage[pid] = true
			warnings = append(warnings, PageDiscoveryWarning{
				Code:     "missing_page_access_token",
				PageID:   pid,
				PageName: strings.TrimSpace(cand.page.Name),
				Source:   cand.source,
				Message:  fmt.Sprintf("Facebook Page %q (%s) from %s is missing a page access token", strings.TrimSpace(cand.page.Name), pid, cand.source),
			})
		}

		igUserID := ""
		if cand.page.InstagramBusinessAccount != nil {
			igUserID = strings.TrimSpace(cand.page.InstagramBusinessAccount.ID)
		}
		if igUserID == "" {
			q := url.Values{}
			q.Set("fields", "instagram_business_account")
			var linkResp struct {
				ID                       string `json:"id"`
				InstagramBusinessAccount *struct {
					ID string `json:"id"`
				} `json:"instagram_business_account,omitempty"`
			}
			if err := c.graph.Get(ctx, pid, c.token, q, &linkResp); err != nil {
				if missingToken {
					// Warning already recorded for this page; do not fail discovery for other pages.
					continue
				}
				return PageDiscoveryResult{}, mapIGPersonalError(err)
			}
			if linkResp.InstagramBusinessAccount != nil {
				igUserID = strings.TrimSpace(linkResp.InstagramBusinessAccount.ID)
			}
		}

		if igUserID == "" {
			continue
		}
		if _, exists := seenIG[igUserID]; exists {
			continue
		}
		seenIG[igUserID] = struct{}{}
		out = append(out, AccountRef{
			ID:       igUserID,
			PageID:   pid,
			PageName: strings.TrimSpace(cand.page.Name),
		})
	}

	return PageDiscoveryResult{
		Accounts: out,
		Warnings: warnings,
	}, nil
}

func (c *HTTPClient) listPagesPaginated(ctx context.Context, endpoint string) ([]rawPageNode, error) {
	var all []rawPageNode
	after := ""
	for pageNum := 0; pageNum < maxDiscoveryPages; pageNum++ {
		q := url.Values{}
		q.Set("fields", "id,name,access_token,instagram_business_account{id}")
		if after != "" {
			q.Set("after", after)
		}
		var resp rawPagesList
		if err := c.graph.Get(ctx, endpoint, c.token, q, &resp); err != nil {
			return nil, mapIGPersonalError(err)
		}
		all = append(all, resp.Data...)
		next := nextCursorFromPaging(resp.Paging, after)
		if next == "" {
			break
		}
		after = next
	}
	return all, nil
}

func (c *HTTPClient) listBusinessesPaginated(ctx context.Context) ([]rawBusinessNode, error) {
	var all []rawBusinessNode
	after := ""
	for pageNum := 0; pageNum < maxDiscoveryPages; pageNum++ {
		q := url.Values{}
		q.Set("fields", "id,name")
		if after != "" {
			q.Set("after", after)
		}
		var resp rawBusinessesList
		if err := c.graph.Get(ctx, "me/businesses", c.token, q, &resp); err != nil {
			return nil, mapIGPersonalError(err)
		}
		all = append(all, resp.Data...)
		next := nextCursorFromPaging(resp.Paging, after)
		if next == "" {
			break
		}
		after = next
	}
	return all, nil
}

func nextCursorFromPaging(p *rawPaging, prevAfter string) string {
	if p == nil || strings.TrimSpace(p.Next) == "" {
		return ""
	}
	if p.Cursors != nil {
		if after := strings.TrimSpace(p.Cursors.After); after != "" && after != prevAfter {
			return after
		}
	}
	u, err := url.Parse(strings.TrimSpace(p.Next))
	if err != nil {
		return ""
	}
	if after := strings.TrimSpace(u.Query().Get("after")); after != "" && after != prevAfter {
		return after
	}
	return ""
}

func hasScope(scopes []string, want string) bool {
	for _, s := range scopes {
		if strings.EqualFold(strings.TrimSpace(s), want) {
			return true
		}
	}
	return false
}
