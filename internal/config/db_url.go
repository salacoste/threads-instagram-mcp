package config

import (
	"fmt"
	"net/url"
	"strings"
)

// DBURL is a parsed database URL or SQLite path (STORY-18-02).
type DBURL struct {
	Raw    string
	Scheme string // "sqlite" or "postgres"
	Path   string // file path (or ":memory:" / "file:...") for sqlite, or URL path for postgres
}

// ParseDBURL parses a --db / --db-path value into a validated DBURL.
// Empty input defaults to sqlite with an empty path.
// Unknown schemes or postgres URLs missing a host return a *KeyError naming "db".
func ParseDBURL(s string) (DBURL, error) {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return DBURL{Raw: "", Scheme: "sqlite", Path: ""}, nil
	}
	if raw == ":memory:" {
		return DBURL{Raw: raw, Scheme: "sqlite", Path: ":memory:"}, nil
	}

	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "file:") {
		return DBURL{Raw: raw, Scheme: "sqlite", Path: raw}, nil
	}

	if strings.HasPrefix(lower, "sqlite://") {
		rest := raw[len("sqlite://"):]
		return DBURL{Raw: raw, Scheme: "sqlite", Path: rest}, nil
	}
	if strings.HasPrefix(lower, "sqlite:") {
		rest := raw[len("sqlite:"):]
		return DBURL{Raw: raw, Scheme: "sqlite", Path: rest}, nil
	}

	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return DBURL{}, &KeyError{
				Key:   "db",
				Value: raw,
				Hint:  fmt.Sprintf("invalid postgres URL for --db: %v", err),
			}
		}
		if strings.TrimSpace(u.Hostname()) == "" {
			return DBURL{}, &KeyError{
				Key:   "db",
				Value: raw,
				Hint:  "postgres URL for --db must include a non-empty host (e.g. --db=postgres://host/dbname)",
			}
		}
		return DBURL{Raw: raw, Scheme: "postgres", Path: u.Path}, nil
	}

	if idx := strings.Index(raw, "://"); idx > 0 {
		scheme := strings.ToLower(raw[:idx])
		return DBURL{}, &KeyError{
			Key:   "db",
			Value: raw,
			Hint:  fmt.Sprintf("unsupported database scheme %q for --db; use sqlite:///path or postgres://host/dbname", scheme),
		}
	}

	// Plain filesystem path defaults to SQLite.
	return DBURL{Raw: raw, Scheme: "sqlite", Path: raw}, nil
}
