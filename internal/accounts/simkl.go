package accounts

// Simkl's real contract: JSON token exchange, authorization code, and
// no refresh grant and no stated expiry in its token response — so
// expiry honesty here is "until revoked", never an invented lifetime.
func simklProvider() Provider {
	return Provider{
		ID: "simkl", Label: "Simkl",
		RegistrationURL: "https://simkl.com/oauth/applications",
		AuthorizeURL:    "https://simkl.com/oauth/authorize",
		TokenURL:        "https://api.simkl.com/oauth/access_token",
		ProfileURL:      "https://api.simkl.com/users/me/settings",
		ClientIDHeader:  "simkl-api-key",
		AuthCode:        true,
		TokenJSON:       true,
	}
}
