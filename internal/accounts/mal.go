package accounts

// MyAnimeList's real contract: form token calls, authorization code
// with PKCE (S256), refresh tokens issued, profile at /users/@me.
func malProvider() Provider {
	return Provider{
		ID: "mal", Label: "MyAnimeList",
		RegistrationURL: "https://myanimelist.net/apidocs",
		AuthorizeURL:    "https://myanimelist.net/v1/oauth2/authorize",
		TokenURL:        "https://myanimelist.net/v1/oauth2/token",
		ProfileURL:      "https://api.myanimelist.net/users/@me",
		AuthCode:        true, PKCE: true, Refresh: true,
	}
}
