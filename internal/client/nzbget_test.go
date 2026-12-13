package client

import (
	"errors"
	"testing"
)

// TestNZBGetContract pins the reachable NZBGet seam: the admitted
// configuration inventory and protocol validation. No RPC driver exists yet,
// so nothing here claims a wire exchange; the persistence and HTTP arms stay
// blocked outside this file's reach (see the slice return).
func TestNZBGetContract(t *testing.T) {
	t.Run("inventory", func(t *testing.T) {
		schema, err := defaultSchema(ClientNZBGet, "nzbget", "24.0", "24.0")
		if err != nil || schema.ID != "nzbget.nzbget" {
			t.Fatalf("schema = %+v, %v", schema, err)
		}
		byField := map[string]FieldSchema{}
		for _, f := range schema.Fields {
			byField[f.Field] = f
		}
		for _, name := range []string{"username", "password"} {
			if f := byField[name]; !f.Secret || f.Required {
				t.Fatalf("%s field = %+v, want optional secret", name, f)
			}
		}
		if f := byField["addPaused"]; f.Type != "boolean" || f.Secret {
			t.Fatalf("addPaused field = %+v, want boolean setting", f)
		}
		if f := byField["category"]; f.Type != "text" || f.MaxLength != 64 {
			t.Fatalf("category field = %+v, want text category setting", f)
		}
		for _, name := range []string{"removeCompletedDownloads", "removeFailedDownloads"} {
			if f, ok := byField[name]; !ok || !f.Nullable {
				t.Fatalf("%s field = %+v, %v, want nullable", name, f, ok)
			}
		}
	})

	t.Run("wrongimplementation", func(t *testing.T) {
		if _, err := defaultSchema(ClientNZBGet, "sabnzbd", "24.0", "24.0"); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("err = %v, want ErrConfigSchema", err)
		}
	})

	t.Run("protocol", func(t *testing.T) {
		base := ClientConfig{
			ID: "usenet", Kind: ClientNZBGet, Name: "Usenet", Enabled: true,
			Priority: 5, Implementation: "nzbget", Version: "24.0", APIVersion: "24.0",
			OriginScheme: "http", OriginHost: "127.0.0.1", OriginPort: 6789, ScopeRevision: 1,
			Settings: map[string]string{},
		}
		usenet := base
		usenet.Protocol = ProtocolUsenet
		if err := validateConfig(usenet, ConfigSchema{}); err != nil {
			t.Fatalf("usenet protocol err = %v, want nil", err)
		}
		torrent := base
		torrent.Protocol = ProtocolTorrent
		if err := validateConfig(torrent, ConfigSchema{}); !errors.Is(err, ErrConfigField) {
			t.Fatalf("torrent protocol err = %v, want ErrConfigField", err)
		}
		if got := defaultConfig(ConfigSave{
			Request:        ConfigRequest{ClientID: "usenet"},
			Kind:           ClientNZBGet,
			Implementation: "nzbget", Version: "24.0", APIVersion: "24.0",
		}); got.Protocol != ProtocolUsenet {
			t.Fatalf("default protocol = %q, want usenet", got.Protocol)
		}
	})
}
