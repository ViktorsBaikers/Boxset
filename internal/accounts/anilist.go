package accounts

// AniList's real contract: form token exchange, authorization code,
// a long-lived access token (~1 year expires_in) and no refresh
// grant — expiry therefore means reconnect, never a silent refresh.
// Profile is the GraphQL Viewer query.
func anilistProvider() Provider {
	return Provider{
		ID: "anilist", Label: "AniList",
		RegistrationURL: "https://anilist.co/settings/developer",
		AuthorizeURL:    "https://anilist.co/api/v2/oauth/authorize",
		TokenURL:        "https://anilist.co/api/v2/oauth/token",
		ProfileURL:      "https://anilist.co/api/v2",
		ProfilePOST:     true,
		AuthCode:        true,
	}
}
