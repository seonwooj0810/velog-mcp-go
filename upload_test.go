package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func pngBytes(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// withUploadServer points uploadImage at a fake server and sets test tokens.
func withUploadServer(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	srv := httptest.NewServer(h)
	oldEndpoint, oldAT, oldRT := uploadEndpoint, accessToken, refreshToken
	uploadEndpoint, accessToken, refreshToken = srv.URL, "at-1", "rt-1"
	t.Cleanup(func() {
		srv.Close()
		uploadEndpoint, accessToken, refreshToken = oldEndpoint, oldAT, oldRT
	})
}

func TestUploadImageSendsFieldsAndCookies(t *testing.T) {
	var gotType, gotRef, gotName, gotMIME, gotCookies string
	var gotSize int
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("multipart: %v", err)
		}
		f, hdr, err := r.FormFile("image")
		if err != nil {
			t.Errorf("image part: %v", err)
			return
		}
		gotSize = int(hdr.Size)
		gotName, gotMIME = hdr.Filename, hdr.Header.Get("Content-Type")
		f.Close()
		gotType, gotRef = r.FormValue("type"), r.FormValue("ref_id")
		for _, c := range r.Cookies() {
			gotCookies += c.Name + "=" + c.Value + ";"
		}
		w.Write([]byte(`{"path":"https://velog.velcdn.com/images/u/post/x/image.png"}`))
	})
	data := pngBytes(t)
	url, err := uploadImage(context.Background(), uploadImageInput{Path: writeFile(t, "diagram.png", data), RefID: "post-1"})
	if err != nil {
		t.Fatal(err)
	}
	if url != "https://velog.velcdn.com/images/u/post/x/image.png" {
		t.Errorf("url = %s", url)
	}
	if gotType != "post" || gotRef != "post-1" || gotName != "diagram.png" || gotMIME != "image/png" || gotSize != len(data) {
		t.Errorf("fields: type=%q ref=%q name=%q mime=%q size=%d", gotType, gotRef, gotName, gotMIME, gotSize)
	}
	if !strings.Contains(gotCookies, "access_token=at-1;") || !strings.Contains(gotCookies, "refresh_token=rt-1;") {
		t.Errorf("cookies = %q", gotCookies)
	}
}

func TestUploadImageOmitsRefIDWhenEmpty(t *testing.T) {
	var hasRef bool
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		_, hasRef = r.MultipartForm.Value["ref_id"]
		w.Write([]byte(`{"path":"https://x/y.png"}`))
	})
	if _, err := uploadImage(context.Background(), uploadImageInput{Path: writeFile(t, "a.png", pngBytes(t))}); err != nil {
		t.Fatal(err)
	}
	if hasRef {
		t.Error("ref_id must not be sent when empty")
	}
}

func TestUploadImageRefusesNonImageEvenWithImageExtension(t *testing.T) {
	called := false
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) { called = true })
	_, err := uploadImage(context.Background(), uploadImageInput{Path: writeFile(t, "secret.png", []byte("password=hunter2\n"))})
	if err == nil || !strings.Contains(err.Error(), "not a supported image") {
		t.Fatalf("err = %v", err)
	}
	if called {
		t.Error("a non-image file reached the server")
	}
}

func TestUploadImageRejectsBadInput(t *testing.T) {
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("server must not be called") })
	old := maxUploadBytes
	maxUploadBytes = 8
	defer func() { maxUploadBytes = old }()
	for name, in := range map[string]uploadImageInput{
		"empty path": {},
		"missing":    {Path: filepath.Join(t.TempDir(), "nope.png")},
		"too big":    {Path: writeFile(t, "big.png", pngBytes(t))},
		"bad type":   {Path: writeFile(t, "a.png", pngBytes(t)), Type: "banner"},
	} {
		if _, err := uploadImage(context.Background(), in); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestUploadImageNeedsToken(t *testing.T) {
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) { t.Error("server must not be called") })
	accessToken, refreshToken = "", ""
	if _, err := uploadImage(context.Background(), uploadImageInput{Path: writeFile(t, "a.png", pngBytes(t))}); err == nil {
		t.Fatal("expected a token error")
	}
}

func TestUploadImageSurfacesServerErrors(t *testing.T) {
	withUploadServer(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
	})
	_, err := uploadImage(context.Background(), uploadImageInput{Path: writeFile(t, "a.png", pngBytes(t))})
	if err == nil || !strings.Contains(err.Error(), "413") {
		t.Fatalf("err = %v", err)
	}
}
