package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tok = "secret-token"

func fetcherFor(base string) *attachmentFetcher {
	return newAttachmentFetcher(&http.Client{}, base, tok)
}

func TestFetcher_TokenSentOnFirstHopAndMetadata(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("api_access_token")
		w.Header().Set("Content-Type", "image/png")
		w.Write([]byte("abc"))
	}))
	defer srv.Close()
	data, name, ct, err := fetcherFor(srv.URL).DownloadAttachment(context.Background(), srv.URL+"/files/pic.png")
	if err != nil || string(data) != "abc" || name != "pic.png" || ct != "image/png" || got != tok {
		t.Fatalf("data=%q name=%q ct=%q tok=%q err=%v", data, name, ct, got, err)
	}
}

func TestFetcher_TokenAbsentOnCrossHostRedirect(t *testing.T) {
	var other string
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other = r.Header.Get("api_access_token")
		w.Write([]byte("ok"))
	}))
	defer b.Close()
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, b.URL+"/x", http.StatusFound)
	}))
	defer a.Close()
	if _, _, _, err := fetcherFor(a.URL).DownloadAttachment(context.Background(), a.URL+"/f"); err != nil {
		t.Fatal(err)
	}
	if other != "" {
		t.Fatal("token leaked on cross-host redirect")
	}
}

func TestFetcher_TokenOmittedForNonChatwootHost(t *testing.T) {
	var got = "unset"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("api_access_token")
	}))
	defer srv.Close()
	if _, _, _, err := fetcherFor("https://chatwoot.invalid").DownloadAttachment(context.Background(), srv.URL+"/f"); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatal("token sent to non-chatwoot host")
	}
}

func TestFetcher_TokenStrippedOnSchemeDowngrade(t *testing.T) {
	var got = "unset"
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("api_access_token")
	}))
	defer plain.Close()
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer tls.Close()
	f := newAttachmentFetcher(tls.Client(), tls.URL, tok)
	if _, _, _, err := f.DownloadAttachment(context.Background(), tls.URL+"/f"); err != nil {
		t.Fatal(err)
	}
	if got != "" {
		t.Fatal("token kept across https->http redirect")
	}
}

func TestFetcher_Rejections(t *testing.T) {
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte("x"), 100))
	}))
	defer big.Close()
	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()
	var loop *httptest.Server
	loop = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, loop.URL+"/again", http.StatusFound)
	}))
	defer loop.Close()

	small := fetcherFor(big.URL)
	small.maxBytes = 50
	cases := map[string]func() error{
		"too large": func() error { _, _, _, e := small.DownloadAttachment(context.Background(), big.URL); return e },
		"non-200": func() error {
			_, _, _, e := fetcherFor(notFound.URL).DownloadAttachment(context.Background(), notFound.URL)
			return e
		},
		"scheme": func() error {
			_, _, _, e := fetcherFor(big.URL).DownloadAttachment(context.Background(), "file:///etc/passwd")
			return e
		},
		"loop": func() error {
			_, _, _, e := fetcherFor(loop.URL).DownloadAttachment(context.Background(), loop.URL)
			return e
		},
	}
	for n, fn := range cases {
		err := fn()
		if err == nil {
			t.Errorf("%s: expected error", n)
		} else if strings.Contains(err.Error(), tok) || strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: error leaks sensitive data: %v", n, err)
		}
	}
}

func TestFetcher_OverallTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer srv.Close()
	f := fetcherFor(srv.URL)
	f.timeout = 100 * time.Millisecond
	start := time.Now()
	if _, _, _, err := f.DownloadAttachment(context.Background(), srv.URL); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("expected timeout error quickly, err=%v", err)
	}
}
