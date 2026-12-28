package domain

// AccountID identifies a connected Meta account.
type AccountID string

// AuthProfile identifies how a Meta account authenticates.
type AuthProfile string

const (
	// AuthThreads is the auth profile for Meta Threads accounts.
	AuthThreads AuthProfile = "threads"
	// AuthIGLogin is the Instagram Login OAuth profile (graph.instagram.com, IGAA tokens).
	AuthIGLogin AuthProfile = "ig_login"
	// AuthFBLoginPage is the Facebook Login OAuth profile via a linked Page (graph.facebook.com).
	AuthFBLoginPage AuthProfile = "fb_login_page"
	// AuthUnified is the Unified Login profile using a System User Access Token (graph.facebook.com).
	AuthUnified AuthProfile = "unified"
)
