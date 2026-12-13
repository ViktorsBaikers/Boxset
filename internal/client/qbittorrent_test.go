package client

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type qbitExchange struct {
	method string
	host   string
	path   string
	body   []byte
	header http.Header
}

func newQbitTestServer(t *testing.T, addResponse string) (*httptest.Server, *[]qbitExchange, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var exchanges []qbitExchange
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		exchanges = append(exchanges, qbitExchange{method: r.Method, host: r.Host, path: r.URL.Path, body: body, header: r.Header.Clone()})
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			_, _ = io.WriteString(w, "v5.0.0")
		case "/api/v2/torrents/info":
			_, _ = io.WriteString(w, `[{"hash":"h1","name":"One","size":10,"state":"uploading"},{"hash":"h2","name":"Two","size":20,"state":"paused"}]`)
		case "/api/v2/torrents/add":
			_, _ = io.WriteString(w, addResponse)
		case "/api/v2/torrents/delete":
			_, _ = io.WriteString(w, "")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &exchanges, &mu
}

func newQbitDriver(t *testing.T, server *httptest.Server, creds map[string][]byte) *QBittorrent {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "cinema", Kind: ClientQBittorrent, Name: "Cinema", Enabled: true, Protocol: ProtocolTorrent, Priority: 5,
		Implementation: "qbittorrent", Version: "5.0.0", APIVersion: "2",
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "movies", ScopeRevision: 1, Settings: map[string]string{"startPaused": "true"},
	}
	driver, err := NewQBittorrent(cfg, newUploadClient(t, pin), creds)
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func torrentArtifact(data []byte) Artifact {
	return Artifact{Kind: "torrent", SizeBytes: int64(len(data)), Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}}
}

func TestQBittorrentSyncLocateRemove(t *testing.T) {
	server, exchanges, mu := newQbitTestServer(t, "Ok.")
	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	ctx := t.Context()

	members, err := driver.Sync(ctx)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if len(members) != 2 || members[0].ItemID != "h1" || members[0].SizeBytes != 10 || members[1].Name != "Two" || members[1].SizeBytes != 20 {
		t.Fatalf("sync members = %+v", members)
	}
	member, err := driver.Locate(ctx, ItemRef{ClientID: "cinema", ItemID: "h2"})
	if err != nil || member.Name != "Two" || member.SizeBytes != 20 {
		t.Fatalf("locate = %+v, %v", member, err)
	}
	if _, err := driver.Locate(ctx, ItemRef{ClientID: "cinema", ItemID: "missing"}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("locate missing = %v, want ErrItemNotFound", err)
	}
	if _, err := driver.Locate(ctx, ItemRef{ClientID: "other", ItemID: "h1"}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("locate foreign = %v, want ErrItemNotFound", err)
	}
	if err := driver.Remove(ctx, ItemRef{ClientID: "cinema", ItemID: "h2"}); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := driver.Remove(ctx, ItemRef{ClientID: "cinema", ItemID: ""}); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("remove empty = %v, want ErrItemNotFound", err)
	}

	mu.Lock()
	defer mu.Unlock()
	var login, remove *qbitExchange
	for i := range *exchanges {
		switch (*exchanges)[i].path {
		case "/api/v2/auth/login":
			login = &(*exchanges)[i]
		case "/api/v2/torrents/delete":
			remove = &(*exchanges)[i]
		}
	}
	if login == nil || login.method != http.MethodPost {
		t.Fatalf("login exchange = %+v", login)
	}
	wantLogin := url.Values{"username": {"admin"}, "password": {"s3cret"}}.Encode()
	if string(login.body) != wantLogin {
		t.Fatalf("login body = %q, want %q", login.body, wantLogin)
	}
	if remove == nil || remove.method != http.MethodPost {
		t.Fatalf("remove exchange = %+v", remove)
	}
	wantRemove := url.Values{"hashes": {"h2"}, "deleteFiles": {"false"}}.Encode()
	if string(remove.body) != wantRemove {
		t.Fatalf("remove body = %q, want %q", remove.body, wantRemove)
	}
	if cookie := remove.header.Get("Cookie"); cookie != "SID=session" {
		t.Fatalf("remove cookie = %q, want SID=session", cookie)
	}
	if got := login.header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Fatalf("login Content-Type = %q, want application/x-www-form-urlencoded", got)
	}
	if got := remove.header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
		t.Fatalf("remove Content-Type = %q, want application/x-www-form-urlencoded", got)
	}
}

func TestQBittorrentAddRefusals(t *testing.T) {
	server, _, _ := newQbitTestServer(t, "Fails.")
	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	ctx := t.Context()
	data := []byte("d4:infod4:name4:testee")

	if _, err := driver.Add(ctx, Submission{ClientID: "other", Title: "Release", Protocol: ProtocolTorrent}, torrentArtifact(data)); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add foreign client = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolUsenet}, torrentArtifact(data)); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add wrong protocol = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolTorrent}, Artifact{SizeBytes: 0, Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	}}); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add zero size = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolTorrent}, Artifact{SizeBytes: int64(len(data))}); !errors.Is(err, ErrConfigField) {
		t.Fatalf("add nil open = %v, want ErrConfigField", err)
	}
	if _, err := driver.Add(ctx, Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolTorrent}, torrentArtifact(data)); err == nil || !strings.Contains(err.Error(), "refused the torrent") {
		t.Fatalf("add refused response = %v, want a refusal", err)
	}
}

func TestQBittorrentAddMagnet(t *testing.T) {
	const magnet = "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
	submission := Submission{ClientID: "cinema", Title: "Dune", Protocol: ProtocolTorrent}
	creds := map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")}

	t.Run("the exact urls body reaches the configured origin", func(t *testing.T) {
		server, exchanges, mu := newQbitTestServer(t, "Ok.")
		driver := newQbitDriver(t, server, creds)
		ref, err := driver.AddMagnet(t.Context(), submission, magnet)
		if err != nil {
			t.Fatalf("add magnet: %v", err)
		}
		if ref.ClientID != "cinema" {
			t.Fatalf("ref = %+v", ref)
		}
		mu.Lock()
		defer mu.Unlock()
		var add *qbitExchange
		for i := range *exchanges {
			if (*exchanges)[i].path == "/api/v2/torrents/add" {
				add = &(*exchanges)[i]
			}
		}
		if add == nil || add.method != http.MethodPost {
			t.Fatalf("add exchange = %+v", add)
		}
		if want := (url.Values{"urls": []string{magnet}}).Encode(); string(add.body) != want {
			t.Fatalf("add body = %q, want %q", add.body, want)
		}
		if got := add.header.Get("Content-Type"); got != "application/x-www-form-urlencoded" {
			t.Fatalf("add Content-Type = %q, want application/x-www-form-urlencoded", got)
		}
		if want := server.Listener.Addr().String(); add.host != want {
			t.Fatalf("add host = %q, want the configured origin %q", add.host, want)
		}
		if cookie := add.header.Get("Cookie"); cookie != "SID=session" {
			t.Fatalf("add cookie = %q, want SID=session", cookie)
		}
	})

	t.Run("config and protocol refusals send nothing", func(t *testing.T) {
		server, exchanges, mu := newQbitTestServer(t, "Ok.")
		driver := newQbitDriver(t, server, creds)
		if _, err := driver.AddMagnet(t.Context(), Submission{ClientID: "other", Protocol: ProtocolTorrent}, magnet); !errors.Is(err, ErrConfigField) {
			t.Fatalf("foreign client = %v, want ErrConfigField", err)
		}
		if _, err := driver.AddMagnet(t.Context(), Submission{ClientID: "cinema", Protocol: ProtocolUsenet}, magnet); !errors.Is(err, ErrConfigField) {
			t.Fatalf("wrong protocol = %v, want ErrConfigField", err)
		}
		if _, err := driver.AddMagnet(t.Context(), submission, ""); !errors.Is(err, ErrConfigField) {
			t.Fatalf("empty magnet = %v, want ErrConfigField", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(*exchanges) != 0 {
			t.Fatalf("a refused magnet made %d requests", len(*exchanges))
		}
	})

	t.Run("a refused answer is an error", func(t *testing.T) {
		server, _, _ := newQbitTestServer(t, "Fails.")
		driver := newQbitDriver(t, server, creds)
		if _, err := driver.AddMagnet(t.Context(), submission, magnet); err == nil || !strings.Contains(err.Error(), "refused the magnet") {
			t.Fatalf("refused answer = %v", err)
		}
	})

	t.Run("a non-2xx answer is an error", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/auth/login" {
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
				_, _ = io.WriteString(w, "Ok.")
				return
			}
			w.WriteHeader(http.StatusBadRequest)
		}))
		t.Cleanup(server.Close)
		driver := newQbitDriver(t, server, creds)
		if _, err := driver.AddMagnet(t.Context(), submission, magnet); err == nil || !strings.Contains(err.Error(), "400") {
			t.Fatalf("non-2xx answer = %v", err)
		}
	})

	t.Run("a timed-out answer is an error", func(t *testing.T) {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v2/auth/login" {
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
				_, _ = io.WriteString(w, "Ok.")
				return
			}
			time.Sleep(2 * time.Second)
		}))
		t.Cleanup(server.Close)
		driver := newQbitDriver(t, server, creds)
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		if _, err := driver.AddMagnet(ctx, submission, magnet); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timed-out add = %v, want its context deadline", err)
		}
	})
}

func TestQBittorrentExpiredCookie(t *testing.T) {
	var mu sync.Mutex
	logins, versions := 0, 0
	var seen []string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			mu.Lock()
			logins++
			value := fmt.Sprintf("session-%d", logins)
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: value})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			mu.Lock()
			versions++
			seen = append(seen, r.Header.Get("Cookie"))
			mu.Unlock()
			if r.Header.Get("Cookie") == "SID=session-1" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = io.WriteString(w, "v5.0.0")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	if err := driver.Test(t.Context()); err != nil {
		t.Fatalf("expired cookie test: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if logins != 2 || versions != 2 {
		t.Fatalf("logins=%d versions=%d, want one forced re-login after the refusal", logins, versions)
	}
	if len(seen) != 2 || seen[0] != "SID=session-1" || seen[1] != "SID=session-2" {
		t.Fatalf("version cookies = %v, want the refused SID then the fresh one", seen)
	}
}

func TestQBittorrentConcurrentRenewSingleLogin(t *testing.T) {
	const consumers = 8
	var mu sync.Mutex
	logins, arrivals, successes := 0, 0, 0
	allArrived := make(chan struct{})
	freshReady := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			mu.Lock()
			logins++
			value := fmt.Sprintf("session-%d", logins)
			first := logins == 1
			mu.Unlock()
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: value})
			_, _ = io.WriteString(w, "Ok.")
			if first {
				close(freshReady)
			}
		case "/api/v2/app/version":
			if r.Header.Get("Cookie") == "SID=expired" {
				mu.Lock()
				arrivals++
				n := arrivals
				if n == consumers {
					close(allArrived)
				}
				mu.Unlock()
				if n == 1 {
					select {
					case <-allArrived:
					case <-time.After(5 * time.Second):
					}
				} else {
					select {
					case <-freshReady:
					case <-time.After(5 * time.Second):
					}
				}
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			successes++
			mu.Unlock()
			_, _ = io.WriteString(w, "v5.0.0")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)

	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	driver.mu.Lock()
	driver.cookie = "SID=expired"
	driver.mu.Unlock()

	errs := make(chan error, consumers)
	for i := range consumers {
		op := outbound.Op{
			Name:   fmt.Sprintf("qbittorrent.version.consumer-%d", i),
			Method: http.MethodGet,
			URL:    &url.URL{Scheme: driver.cfg.OriginScheme, Host: net.JoinHostPort(driver.cfg.OriginHost, strconv.Itoa(driver.cfg.OriginPort)), Path: "/api/v2/app/version"},
			Safe:   true,
		}
		go func() { _, err := driver.authenticated(context.Background(), op); errs <- err }()
	}
	for range consumers {
		if err := <-errs; err != nil {
			t.Errorf("concurrent refused consumer: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if logins != 1 || arrivals != consumers || successes != consumers {
		t.Fatalf("logins=%d arrivals=%d successes=%d, want 1 physical login for %d concurrent refused consumers, all retried successfully",
			logins, arrivals, successes, consumers)
	}
}

func TestMultipartArtifactBoundary(t *testing.T) {
	const boundary = "boxset-0123456789abcdef0123456789abcdef"
	generator := func() (string, error) { return boundary, nil }
	fields := []formField{{name: "category", value: "movies"}}

	collided := torrentArtifact([]byte("payload " + boundary + " tail"))
	source, _, err := multipartArtifact(t.Context(), collided, "torrents", "Release.torrent", "application/x-bittorrent", fields, generator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Open(t.Context()); !errors.Is(err, ErrArtifactBoundary) {
		t.Fatalf("artifact containing the boundary = %v, want ErrArtifactBoundary", err)
	}

	// A token straddling the 32 KiB scan window is still found: the reader keeps
	// its overlap tail between reads.
	straddle := bytes.Repeat([]byte("a"), 40000)
	copy(straddle[32767:], boundary)
	straddleSource, _, err := multipartArtifact(t.Context(), torrentArtifact(straddle), "torrents", "Release.torrent", "application/x-bittorrent", fields, generator)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := straddleSource.Open(t.Context()); !errors.Is(err, ErrArtifactBoundary) {
		t.Fatalf("boundary straddling 32768 = %v, want ErrArtifactBoundary", err)
	}

	// The framing length is fixed, so a generator of a different token length is
	// refused before any artifact byte is framed.
	shortGenerator := func() (string, error) { return multipartBoundaryPrefix + "short", nil }
	if _, _, err := multipartArtifact(t.Context(), torrentArtifact([]byte("payload")), "torrents", "Release.torrent", "application/x-bittorrent", fields, shortGenerator); !errors.Is(err, ErrConfigField) {
		t.Fatalf("wrong-length boundary = %v, want ErrConfigField", err)
	}

	clean := []byte("payload without a collision")
	cleanSource, cleanContentType, err := multipartArtifact(t.Context(), torrentArtifact(clean), "torrents", "Release.torrent", "application/x-bittorrent", fields, generator)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := cleanSource.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	assertMultipartBody(t, body, clean, "torrents", "Release.torrent", "application/x-bittorrent", fields)
	if int64(len(body)) != cleanSource.Length {
		t.Fatalf("body length = %d, want %d", len(body), cleanSource.Length)
	}
	if want := "multipart/form-data; boundary=" + boundary; cleanContentType != want {
		t.Fatalf("multipart Content-Type = %q, want %q", cleanContentType, want)
	}
}

// assertMultipartBody rebuilds the expected framing by hand, so a wrong shared
// builder cannot satisfy its own assertion.
func assertMultipartBody(t *testing.T, body, artifact []byte, field, filename, contentType string, fields []formField) {
	t.Helper()
	firstCRLF := bytes.Index(body, []byte("\r\n"))
	if !bytes.HasPrefix(body, []byte("--")) || firstCRLF < 3 {
		t.Fatalf("multipart body does not begin with a boundary line: %q", body[:min(len(body), 48)])
	}
	boundary := string(body[2:firstCRLF])
	var want bytes.Buffer
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		want.WriteString("--" + boundary + "\r\nContent-Disposition: form-data; name=\"" + f.name + "\"\r\n\r\n" + f.value + "\r\n")
	}
	want.WriteString("--" + boundary + "\r\nContent-Disposition: form-data; name=\"" + field + "\"; filename=\"" + filename + "\"\r\nContent-Type: " + contentType + "\r\n\r\n")
	want.Write(artifact)
	want.WriteString("\r\n--" + boundary + "--\r\n")
	if !bytes.Equal(body, want.Bytes()) {
		t.Fatalf("multipart body is not the exact framing: got %d bytes, want %d", len(body), want.Len())
	}
	if count := bytes.Count(body, artifact); count != 1 {
		t.Fatalf("artifact occurrences = %d, want 1", count)
	}
}

func TestQBittorrentAddContentType(t *testing.T) {
	server, exchanges, mu := newQbitTestServer(t, "Ok.")
	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	data := []byte("d4:infod4:name4:testee")
	ref, err := driver.Add(t.Context(), Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolTorrent}, torrentArtifact(data))
	if err != nil || ref.ClientID != "cinema" {
		t.Fatalf("add = %+v, %v", ref, err)
	}
	mu.Lock()
	defer mu.Unlock()
	var add *qbitExchange
	for i := range *exchanges {
		if (*exchanges)[i].path == "/api/v2/torrents/add" {
			add = &(*exchanges)[i]
		}
	}
	if add == nil {
		t.Fatal("no add exchange recorded")
	}
	contentType := add.header.Get("Content-Type")
	boundary, ok := strings.CutPrefix(contentType, "multipart/form-data; boundary=")
	if !ok || boundary == "" {
		t.Fatalf("add Content-Type = %q, want multipart/form-data with boundary", contentType)
	}
	if want := "--" + boundary + "\r\n"; !bytes.HasPrefix(add.body, []byte(want)) {
		t.Fatalf("add body does not open with the Content-Type boundary %q: %q", boundary, add.body[:min(len(add.body), 64)])
	}
}

func TestQBittorrentIssuedCookieName(t *testing.T) {
	var mu sync.Mutex
	var versionCookie string
	var server *httptest.Server
	server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/auth/login":
			port := server.Listener.Addr().(*net.TCPAddr).Port
			http.SetCookie(w, &http.Cookie{Name: fmt.Sprintf("QBT_SID_%d", port), Value: "abc123"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			mu.Lock()
			versionCookie = r.Header.Get("Cookie")
			mu.Unlock()
			_, _ = io.WriteString(w, "v5.3.0")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
	if err := driver.Test(t.Context()); err != nil {
		t.Fatalf("test with issued cookie name: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := fmt.Sprintf("QBT_SID_%d=abc123", server.Listener.Addr().(*net.TCPAddr).Port)
	if versionCookie != want {
		t.Fatalf("version Cookie = %q, want the issued pair verbatim %q", versionCookie, want)
	}
}

func TestQBittorrentForeignCookieNameRefused(t *testing.T) {
	for _, name := range []string{"Evil", "QBT_SID_9999", "SID2"} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/auth/login":
				http.SetCookie(w, &http.Cookie{Name: name, Value: "abc123"})
				_, _ = io.WriteString(w, "Ok.")
			default:
				http.NotFound(w, r)
			}
		}))
		driver := newQbitDriver(t, server, map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
		err := driver.Test(t.Context())
		server.Close()
		if err == nil || !strings.Contains(err.Error(), "no session") {
			t.Fatalf("cookie %q: err = %v, want the no-session refusal", name, err)
		}
	}
}

// TestQBittorrentContract proves recoverable acceptance: the exact infohash is
// known before the send, rides back on success and on an unknown outcome, and
// is never invented for a definite refusal or an unobserved content path.
func TestQBittorrentContract(t *testing.T) {
	creds := map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")}
	info := "d6:lengthi1e4:name4:test12:piece lengthi16384e6:pieces20:01234567890123456789e"
	doc := []byte("d4:info" + info + "e")
	sum := sha1.Sum([]byte(info))
	wantHash := hex.EncodeToString(sum[:])
	submission := Submission{ClientID: "cinema", Title: "Release", Protocol: ProtocolTorrent}

	t.Run("add returns the exact hash", func(t *testing.T) {
		server, exchanges, mu := newQbitTestServer(t, "Ok.")
		driver := newQbitDriver(t, server, creds)
		ref, err := driver.Add(t.Context(), submission, torrentArtifact(doc))
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want item %q", ref, wantHash)
		}
		mu.Lock()
		adds := 0
		for _, ex := range *exchanges {
			if ex.path == "/api/v2/torrents/add" {
				adds++
			}
		}
		mu.Unlock()
		if adds != 1 {
			t.Fatalf("adds = %d, want exactly 1", adds)
		}
	})

	t.Run("magnet hashes normalize to the observed hex identity", func(t *testing.T) {
		server, _, _ := newQbitTestServer(t, "Ok.")
		driver := newQbitDriver(t, server, creds)
		upper := "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567"
		ref, err := driver.AddMagnet(t.Context(), submission, upper)
		if err != nil {
			t.Fatalf("add magnet: %v", err)
		}
		if want := "0123456789abcdef0123456789abcdef01234567"; ref.ItemID != want {
			t.Fatalf("ref = %+v, want item %q", ref, want)
		}
		raw := bytes.Repeat([]byte{0x61}, 20)
		b32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
		ref, err = driver.AddMagnet(t.Context(), submission, "magnet:?xt=urn:btih:"+b32)
		if err != nil {
			t.Fatalf("add base32 magnet: %v", err)
		}
		if want := hex.EncodeToString(raw); ref.ItemID != want {
			t.Fatalf("ref = %+v, want item %q", ref, want)
		}
	})

	t.Run("a definite refusal invents no item identity", func(t *testing.T) {
		server, _, _ := newQbitTestServer(t, "Fails.")
		driver := newQbitDriver(t, server, creds)
		ref, err := driver.Add(t.Context(), submission, torrentArtifact(doc))
		if !errors.Is(err, ErrClientRejected) {
			t.Fatalf("add = %v, want ErrClientRejected", err)
		}
		if ref.ItemID != "" {
			t.Fatalf("ref = %+v, want no item on a definite refusal", ref)
		}
	})

	t.Run("an unknown outcome keeps the hash and is never resent", func(t *testing.T) {
		var adds int
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/auth/login":
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
				_, _ = io.WriteString(w, "Ok.")
			case "/api/v2/torrents/add":
				adds++
				conn, _, err := w.(http.Hijacker).Hijack()
				if err == nil {
					_ = conn.Close()
				}
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(server.Close)
		driver := newQbitDriver(t, server, creds)
		ref, err := driver.Add(t.Context(), submission, torrentArtifact(doc))
		if err == nil {
			t.Fatal("add on a dropped connection = nil, want an unknown-outcome error")
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want hash %q retained for reconciliation (err %v)", ref, wantHash, err)
		}
		if adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1 (no blind resend)", adds)
		}
	})

	t.Run("observe never fabricates a content path from the name", func(t *testing.T) {
		server, _, _ := newQbitTestServer(t, "Ok.")
		driver := newQbitDriver(t, server, creds)
		obs, err := driver.Observe(t.Context())
		if err != nil {
			t.Fatalf("observe: %v", err)
		}
		for _, o := range obs {
			if o.State == ItemCompleted && o.ContentPath != "" {
				t.Fatalf("completed observation %+v carries invented path %q", o, o.ContentPath)
			}
		}
	})
}
