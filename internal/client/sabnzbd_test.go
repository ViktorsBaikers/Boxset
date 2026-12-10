package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
)

type sabExchange struct {
	method string
	body   []byte
	query  url.Values
	header http.Header
}

func newSABDriverServer(t *testing.T, addResponse, queueResponse string) (*httptest.Server, *[]sabExchange, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var exchanges []sabExchange
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		query := r.URL.Query()
		mu.Lock()
		exchanges = append(exchanges, sabExchange{method: r.Method, body: body, query: query, header: r.Header.Clone()})
		mu.Unlock()
		switch query.Get("mode") {
		case "version":
			_, _ = io.WriteString(w, `{"version":"4.0.0"}`)
		case "queue":
			if query.Get("name") == "delete" {
				_, _ = io.WriteString(w, `{"status":true}`)
				return
			}
			_, _ = io.WriteString(w, queueResponse)
		case "addfile":
			_, _ = io.WriteString(w, addResponse)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &exchanges, &mu
}

func newSABDriver(t *testing.T, server *httptest.Server, creds map[string][]byte) *SABnzbd {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "usenet", Kind: ClientSABnzbd, Name: "Usenet", Enabled: true, Protocol: ProtocolUsenet, Priority: 5,
		Implementation: "sabnzbd", Version: "4.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "tv", ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := NewSABnzbd(cfg, newUploadClient(t, pin), creds)
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func nzbArtifact(data []byte) Artifact {
	return Artifact{Kind: "nzb", SizeBytes: int64(len(data)), Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}}
}

const sabQueueTwo = `{"queue":{"slots":[{"nzo_id":"nzo-1","filename":"One","mb":"1.5","status":"Downloading"},{"nzo_id":"nzo-2","filename":"Two","mb":"10","status":"Paused"}]}}`

func TestSABnzbdSyncLocateRemove(t *testing.T) {
	server, exchanges, mu := newSABDriverServer(t, `{"status":true,"nzo_ids":["nzo-9"]}`, sabQueueTwo)
	driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("key")})
	ctx := t.Context()

	members, err := driver.Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(members) != 2 || members[0].ItemID != "nzo-1" || members[0].SizeBytes != 1572864 || members[1].SizeBytes != 10485760 {
		t.Fatalf("sync members = %+v", members)
	}
	member, err := driver.Locate(ctx, ItemRef{ClientID: "usenet", ItemID: "nzo-2"})
	if err != nil || member.Name != "Two" || member.SizeBytes != 10485760 {
		t.Fatalf("locate = %+v, %v", member, err)
	}
	if _, err := driver.Locate(ctx, ItemRef{ClientID: "usenet", ItemID: "missing"}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("locate missing = %v, want ErrItemNotFound", err)
	}
	if _, err := driver.Locate(ctx, ItemRef{ClientID: "other", ItemID: "nzo-1"}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("locate foreign = %v, want ErrItemNotFound", err)
	}
	if err := driver.Remove(ctx, ItemRef{ClientID: "usenet", ItemID: "nzo-2"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := driver.Remove(ctx, ItemRef{ClientID: "usenet", ItemID: ""}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("remove empty = %v, want ErrItemNotFound", err)
	}

	mu.Lock()
	defer mu.Unlock()
	var remove *sabExchange
	for i := range *exchanges {
		if (*exchanges)[i].query.Get("name") == "delete" {
			remove = &(*exchanges)[i]
		}
	}
	if remove == nil || remove.method != http.MethodPost {
		t.Fatalf("remove exchange = %+v", remove)
	}
	for key, want := range map[string]string{"mode": "queue", "output": "json", "name": "delete", "value": "nzo-2", "apikey": "key"} {
		if got := remove.query.Get(key); got != want {
			t.Fatalf("remove query %s = %q, want %q", key, got, want)
		}
	}
}

func TestSABnzbdAddFraming(t *testing.T) {
	server, exchanges, mu := newSABDriverServer(t, `{"status":true,"nzo_ids":["nzo-9"]}`, `{"queue":{"slots":[]}}`)
	driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("key")})
	artifactBytes := []byte("3d3d3d")
	ref, err := driver.Add(t.Context(), Submission{ReleaseKey: "r1", Title: "Release", Protocol: ProtocolUsenet, ClientID: "usenet"}, nzbArtifact(artifactBytes))
	if err != nil || ref.ItemID != "nzo-9" {
		t.Fatalf("sab add = %+v, %v", ref, err)
	}
	mu.Lock()
	defer mu.Unlock()
	var add *sabExchange
	for i := range *exchanges {
		if (*exchanges)[i].query.Get("mode") == "addfile" {
			add = &(*exchanges)[i]
		}
	}
	if add == nil {
		t.Fatal("no addfile exchange recorded")
	}
	if add.method != http.MethodPost {
		t.Fatalf("add method = %q, want POST", add.method)
	}
	for key, want := range map[string]string{"apikey": "key", "mode": "addfile", "output": "json"} {
		if got := add.query.Get(key); got != want {
			t.Fatalf("add query %s = %q, want %q", key, got, want)
		}
	}
	assertMultipartBody(t, add.body, artifactBytes, "name", "Release.nzb", "application/x-nzb", []formField{{name: "cat", value: "tv"}})
	boundary := string(add.body[2:bytes.Index(add.body, []byte("\r\n"))])
	if got, want := add.header.Get("Content-Type"), "multipart/form-data; boundary="+boundary; got != want {
		t.Fatalf("add Content-Type = %q, want %q", got, want)
	}
}

func TestSABnzbdVersionRefusal(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"status":false,"error":"API Key Incorrect"}`)
	}))
	t.Cleanup(server.Close)
	driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("wrong")})
	if err := driver.Test(t.Context()); !errors.Is(err, ErrSABRefused) {
		t.Fatalf("version refusal = %v, want ErrSABRefused", err)
	}
}

func TestSABnzbdAddRefusals(t *testing.T) {
	ctx := t.Context()
	data := []byte("3d3d3d")
	for _, tc := range []struct {
		name     string
		response string
		refused  bool
	}{
		{"refused", `{"status":false,"error":"API Key Incorrect","nzo_ids":[]}`, true},
		{"empty ids", `{"status":true,"nzo_ids":[]}`, true},
		{"empty id", `{"status":true,"nzo_ids":[""]}`, true},
		{"malformed", `not json`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server, _, _ := newSABDriverServer(t, tc.response, `{"queue":{"slots":[]}}`)
			driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("key")})
			_, err := driver.Add(ctx, Submission{ClientID: "usenet", Title: "Release", Protocol: ProtocolUsenet}, nzbArtifact(data))
			if tc.refused {
				if !errors.Is(err, ErrSABRefused) {
					t.Fatalf("add with %s response = %v, want ErrSABRefused", tc.name, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("add with %s response = nil, want an error", tc.name)
			}
		})
	}
	server, _, _ := newSABDriverServer(t, `{"status":true,"nzo_ids":["nzo-9"]}`, `{"queue":{"slots":[]}}`)
	driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("key")})
	if _, err := driver.Add(ctx, Submission{ClientID: "other", Title: "Release", Protocol: ProtocolUsenet}, nzbArtifact(data)); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add foreign client = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "usenet", Title: "Release", Protocol: ProtocolTorrent}, nzbArtifact(data)); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add wrong protocol = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "usenet", Title: "Release", Protocol: ProtocolUsenet}, Artifact{SizeBytes: 0, Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}}); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add zero size = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "usenet", Title: "Release", Protocol: ProtocolUsenet}, Artifact{SizeBytes: int64(len(data))}); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add nil open = %v, want ErrConfigField", err)
	}
}

func TestSABnzbdMalformedQueueSize(t *testing.T) {
	server, _, _ := newSABDriverServer(t, `{"status":true,"nzo_ids":["nzo-9"]}`, `{"queue":{"slots":[{"nzo_id":"nzo-1","filename":"One","mb":"not-a-size"}]}}`)
	driver := newSABDriver(t, server, map[string][]byte{"apiKey": []byte("key")})
	if _, err := driver.Sync(t.Context()); !errors.Is(err, ErrMalformedSize) {
		t.Fatalf("sync with malformed size = %v, want ErrMalformedSize", err)
	}
}

func TestSABnzbdOriginIPv6(t *testing.T) {
	s := &SABnzbd{cfg: ClientConfig{OriginScheme: "http", OriginHost: "::1", OriginPort: 8080}}
	if got := s.api("version", nil).Host; got != "[::1]:8080" {
		t.Fatalf("ipv6 origin host = %q, want [::1]:8080", got)
	}
}

func TestParseMegabytes(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		ok   bool
	}{
		{"1", 1048576, true},
		{"1.0", 1048576, true},
		{"1.5", 1572864, true},
		{" 2.25 MB ", 2359296, true},
		{"0", 0, true},
		{"10", 10485760, true},
		{"", 0, false},
		{"abc", 0, false},
		{"1.2.3", 0, false},
		{"-1", 0, false},
		{"1e3", 0, false},
		{"999999999999999999999", 0, false},
	} {
		got, err := parseMegabytes(tc.in)
		if tc.ok {
			if err != nil || got != tc.want {
				t.Fatalf("parseMegabytes(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
			}
			continue
		}
		if !errors.Is(err, ErrMalformedSize) {
			t.Fatalf("parseMegabytes(%q) = %d, %v; want ErrMalformedSize", tc.in, got, err)
		}
	}
}
