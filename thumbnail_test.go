package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const tricky = "## 제목\n\n```go\nfmt.Println(\"a\\tb\")  // 백틱 ` 와 \\ 와 \"따옴표\"\n```\n\r\n끝   공백  \n"

// fakeVelog serves the GraphQL and upload endpoints. state.post is what the next read returns.
type fakeVelog struct {
	post       map[string]any
	editInput  map[string]any
	uploaded   bool
	mutateBody bool // simulate a server that alters the body on save
	mutateSlug bool // simulate a server that regenerates the slug from the new title
	mutateTime bool // simulate a server that bumps the release time on save
}

func (f *fakeVelog) handler(t *testing.T) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/upload", func(w http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		if r.FormValue("ref_id") != f.post["id"] {
			t.Errorf("ref_id = %q, want the post id", r.FormValue("ref_id"))
		}
		f.uploaded = true
		w.Write([]byte(`{"path":"https://cdn.example/thumb.png"}`))
	})
	mux.HandleFunc("/graphql", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &req)
		if strings.Contains(req.Query, "mutation EditPost") {
			f.editInput = req.Variables["input"].(map[string]any)
			f.post["thumbnail"] = f.editInput["thumbnail"]
			f.post["title"] = f.editInput["title"]
			if f.mutateSlug {
				f.post["url_slug"] = "regenerated-slug"
			}
			if f.mutateTime {
				f.post["released_at"] = "2099-01-01T00:00:00Z"
			}
			if f.mutateBody {
				f.post["body"] = f.post["body"].(string) + " "
			}
			w.Write([]byte(`{"data":{"editPost":{"id":"p1","url_slug":"s"}}}`))
			return
		}
		out, _ := json.Marshal(map[string]any{"data": map[string]any{"post": f.post}})
		w.Write(out)
	})
	return mux
}

func withFakeVelog(t *testing.T, f *fakeVelog) {
	srv := httptest.NewServer(f.handler(t))
	oldE, oldU, oldAT, oldRT := endpoint, uploadEndpoint, accessToken, refreshToken
	endpoint, uploadEndpoint, accessToken, refreshToken = srv.URL+"/graphql", srv.URL+"/upload", "at", "rt"
	t.Cleanup(func() {
		srv.Close()
		endpoint, uploadEndpoint, accessToken, refreshToken = oldE, oldU, oldAT, oldRT
	})
}

func basePost() map[string]any {
	return map[string]any{
		"id": "p1", "title": "T", "body": tricky, "url_slug": "s", "released_at": "2026-10-16T15:13:21.461Z", "short_description": "desc",
		"thumbnail": nil, "is_private": false, "is_temp": false, "tags": []string{"Go", "Kubernetes"},
		"series": map[string]any{"id": "ser1"},
	}
}

func TestSetThumbnailResendsEverythingUnchanged(t *testing.T) {
	f := &fakeVelog{post: basePost()}
	withFakeVelog(t, f)
	status, url, err := setThumbnail(context.Background(), "u", "s", writeFile(t, "t.png", pngBytes(t)), false)
	if err != nil || status != "SET" || url != "https://cdn.example/thumb.png" {
		t.Fatalf("got %q %q %v", status, url, err)
	}
	in := f.editInput
	if in["body"] != tricky {
		t.Errorf("body changed:\n got %q\nwant %q", in["body"], tricky)
	}
	if in["title"] != "T" || in["url_slug"] != "s" || in["is_temp"] != false || in["is_private"] != false || in["series_id"] != "ser1" {
		t.Errorf("fields not preserved: %v", in)
	}
	if tags := in["tags"].([]any); len(tags) != 2 || tags[0] != "Go" {
		t.Errorf("tags = %v", in["tags"])
	}
	if meta := in["meta"].(map[string]any); meta["short_description"] != "desc" {
		t.Errorf("meta = %v", in["meta"])
	}
}

func TestSetThumbnailSkipsAPostThatAlreadyHasOne(t *testing.T) {
	p := basePost()
	p["thumbnail"] = "https://cdn.example/existing.png"
	f := &fakeVelog{post: p}
	withFakeVelog(t, f)
	status, url, err := setThumbnail(context.Background(), "u", "s", writeFile(t, "t.png", pngBytes(t)), false)
	if err != nil || status != "SKIPPED" || url != "https://cdn.example/existing.png" {
		t.Fatalf("got %q %q %v", status, url, err)
	}
	if f.uploaded || f.editInput != nil {
		t.Error("nothing should be uploaded or edited")
	}
}

func TestSetThumbnailRefusesADraft(t *testing.T) {
	p := basePost()
	p["is_temp"] = true
	f := &fakeVelog{post: p}
	withFakeVelog(t, f)
	if _, _, err := setThumbnail(context.Background(), "u", "s", writeFile(t, "t.png", pngBytes(t)), false); err == nil {
		t.Fatal("expected an error")
	}
	if f.uploaded || f.editInput != nil {
		t.Error("a draft must not be touched")
	}
}

func TestSetThumbnailFailsLoudlyWhenTheBodyChangedAfterSave(t *testing.T) {
	f := &fakeVelog{post: basePost(), mutateBody: true}
	withFakeVelog(t, f)
	_, _, err := setThumbnail(context.Background(), "u", "s", writeFile(t, "t.png", pngBytes(t)), false)
	if err == nil || !strings.Contains(err.Error(), "body changed") {
		t.Fatalf("err = %v", err)
	}
}

func TestSetThumbnailReplaceOverwritesAnExistingOne(t *testing.T) {
	p := basePost()
	p["thumbnail"] = "https://cdn.example/old.png"
	f := &fakeVelog{post: p}
	withFakeVelog(t, f)
	status, url, err := setThumbnail(context.Background(), "u", "s", writeFile(t, "t.png", pngBytes(t)), true)
	if err != nil || status != "SET" || url != "https://cdn.example/thumb.png" {
		t.Fatalf("got %q %q %v", status, url, err)
	}
	if f.editInput["thumbnail"] != "https://cdn.example/thumb.png" || f.editInput["body"] != tricky {
		t.Errorf("edit = %v", f.editInput)
	}
}

func TestSetTitleChangesOnlyTheTitle(t *testing.T) {
	p := basePost()
	p["thumbnail"] = "https://cdn.example/keep.png"
	f := &fakeVelog{post: p}
	withFakeVelog(t, f)
	status, err := setTitle(context.Background(), "u", "s", "새 제목", "T")
	if err != nil || status != "SET" {
		t.Fatalf("got %q %v", status, err)
	}
	in := f.editInput
	if in["title"] != "새 제목" || in["body"] != tricky || in["url_slug"] != "s" || in["thumbnail"] != "https://cdn.example/keep.png" {
		t.Errorf("edit = %v", in)
	}
	if in["series_id"] != "ser1" || in["is_temp"] != false || in["is_private"] != false {
		t.Errorf("series/visibility lost: %v", in)
	}
	if f.uploaded {
		t.Error("a title change must not upload anything")
	}
}

func TestSetTitleKeepsAnAbsentThumbnailAbsent(t *testing.T) {
	f := &fakeVelog{post: basePost()}
	withFakeVelog(t, f)
	if _, err := setTitle(context.Background(), "u", "s", "새 제목", ""); err != nil {
		t.Fatal(err)
	}
	if v, ok := f.editInput["thumbnail"]; ok && v != nil {
		t.Errorf("thumbnail = %v, want absent", v)
	}
}

func TestSetTitleSkipsRefusesAndGuards(t *testing.T) {
	f := &fakeVelog{post: basePost()}
	withFakeVelog(t, f)
	if status, err := setTitle(context.Background(), "u", "s", "T", ""); err != nil || status != "SKIPPED" || f.editInput != nil {
		t.Errorf("same title: %q %v %v", status, err, f.editInput)
	}
	if _, err := setTitle(context.Background(), "u", "s", "", ""); err == nil {
		t.Error("empty title must be refused")
	}
	if _, err := setTitle(context.Background(), "u", "s", "새 제목", "someone else's title"); err == nil || f.editInput != nil {
		t.Errorf("expect-old mismatch must refuse without editing: %v", err)
	}
	f.post["is_temp"] = true
	if _, err := setTitle(context.Background(), "u", "s", "새 제목", ""); err == nil || f.editInput != nil {
		t.Errorf("a draft must not be touched: %v", err)
	}
}

func TestSetTitleFailsLoudlyIfTheSlugOrReleaseTimeMoves(t *testing.T) {
	for name, f := range map[string]*fakeVelog{
		"slug":    {post: basePost(), mutateSlug: true},
		"release": {post: basePost(), mutateTime: true},
		"body":    {post: basePost(), mutateBody: true},
	} {
		withFakeVelog(t, f)
		if _, err := setTitle(context.Background(), "u", "s", "새 제목", ""); err == nil || !strings.Contains(err.Error(), "verify") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
