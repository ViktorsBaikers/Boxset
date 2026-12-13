package client

import (
	"errors"
	"testing"
)

// TestTransmissionContract pins the reachable Transmission seam: the admitted
// configuration inventory and protocol validation. No RPC driver exists yet,
// so nothing here claims a wire exchange; the persistence and HTTP arms stay
// blocked outside this file's reach (see the slice return).
func TestTransmissionContract(t *testing.T) {
	t.Run("inventory", func(t *testing.T) {
		schema, err := defaultSchema(ClientTransmission, "transmission", "4.0.6", "17")
		if err != nil || schema.ID != "transmission.transmission" {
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
		if f := byField["downloadDir"]; f.Type != "text" || f.MaxLength != 1024 {
			t.Fatalf("downloadDir field = %+v, want text path setting", f)
		}
		if _, ok := byField["category"]; !ok {
			t.Fatalf("schema fields = %+v, want category retained", schema.Fields)
		}
		for _, name := range []string{"removeCompletedDownloads", "removeFailedDownloads"} {
			if f, ok := byField[name]; !ok || !f.Nullable {
				t.Fatalf("%s field = %+v, %v, want nullable", name, f, ok)
			}
		}
	})

	t.Run("wrongimplementation", func(t *testing.T) {
		if _, err := defaultSchema(ClientTransmission, "qbittorrent", "4.0.6", "17"); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("err = %v, want ErrConfigSchema", err)
		}
	})

	t.Run("protocol", func(t *testing.T) {
		base := ClientConfig{
			ID: "torrents", Kind: ClientTransmission, Name: "Torrents", Enabled: true,
			Priority: 5, Implementation: "transmission", Version: "4.0.6", APIVersion: "17",
			OriginScheme: "http", OriginHost: "127.0.0.1", OriginPort: 9091, ScopeRevision: 1,
			Settings: map[string]string{},
		}
		torrent := base
		torrent.Protocol = ProtocolTorrent
		if err := validateConfig(torrent, ConfigSchema{}); err != nil {
			t.Fatalf("torrent protocol err = %v, want nil", err)
		}
		usenet := base
		usenet.Protocol = ProtocolUsenet
		if err := validateConfig(usenet, ConfigSchema{}); !errors.Is(err, ErrConfigField) {
			t.Fatalf("usenet protocol err = %v, want ErrConfigField", err)
		}
		if got := defaultConfig(ConfigSave{
			Request:      ConfigRequest{ClientID: "torrents"},
			Kind:         ClientTransmission,
			Implementation: "transmission", Version: "4.0.6", APIVersion: "17",
		}); got.Protocol != ProtocolTorrent {
			t.Fatalf("default protocol = %q, want torrent", got.Protocol)
		}
	})
}
