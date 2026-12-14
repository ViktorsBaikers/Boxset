package accounts

// Trakt's real contract: JSON token calls, device flow or
// authorization code, refresh tokens issued, profile at /users/me.
// The app is user-registered; no embedded client secret exists here.
func traktProvider() Provider {
	return Provider{
		ID: "trakt", Label: "Trakt",
		RegistrationURL: "https://trakt.tv/oauth/applications",
		AuthorizeURL:    "https://trakt.tv/oauth/authorize",
		TokenURL:        "https://api.trakt.tv/oauth/token",
		DeviceURL:       "https://api.trakt.tv/oauth/device/code",
		ProfileURL:      "https://api.trakt.tv/users/me",
		ClientIDHeader:  "trakt-api-client-id",
		AuthCode:        true, Device: true, Refresh: true, TokenJSON: true,
	}
}
