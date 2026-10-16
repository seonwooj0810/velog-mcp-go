package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
)

// livePost is the subset of a published post that editPost needs back, unchanged.
type livePost struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Body             string   `json:"body"`
	URLSlug          string   `json:"url_slug"`
	ReleasedAt       string   `json:"released_at"`
	ShortDescription string   `json:"short_description"`
	Thumbnail        *string  `json:"thumbnail"`
	IsPrivate        bool     `json:"is_private"`
	IsTemp           bool     `json:"is_temp"`
	Tags             []string `json:"tags"`
	Series           *struct {
		ID string `json:"id"`
	} `json:"series"`
}

func fetchLivePost(ctx context.Context, username, slug string) (*livePost, error) {
	data, err := velogRequest(ctx,
		`query Post($input: ReadPostInput!) {
		   post(input: $input) {
		     id title body url_slug released_at short_description thumbnail is_private is_temp tags
		     series { id }
		   }
		 }`,
		map[string]any{"input": map[string]any{"username": username, "url_slug": slug}}, false)
	if err != nil {
		return nil, err
	}
	var wrap struct {
		Post *livePost `json:"post"`
	}
	if err := json.Unmarshal(data, &wrap); err != nil {
		return nil, err
	}
	if wrap.Post == nil {
		return nil, fmt.Errorf("post not found: @%s/%s", username, slug)
	}
	return wrap.Post, nil
}

// setThumbnail uploads the image for an already published post and re-saves the post with that
// thumbnail. Everything else is sent back exactly as read, and the result is re-read to prove the
// body and title did not change. It is done in code, not by a model: a model re-typing a long body
// can silently alter it.
func setThumbnail(ctx context.Context, username, slug, imagePath string, replace bool) (status, url string, err error) {
	before, err := fetchLivePost(ctx, username, slug)
	if err != nil {
		return "", "", err
	}
	if before.IsTemp {
		return "", "", errors.New("post is an unpublished draft; refusing to touch it")
	}
	if !replace && before.Thumbnail != nil && *before.Thumbnail != "" {
		return "SKIPPED", *before.Thumbnail, nil
	}

	url, err = uploadImage(ctx, uploadImageInput{Path: imagePath, RefID: before.ID})
	if err != nil {
		return "", "", fmt.Errorf("upload: %w", err)
	}

	payload := resavePayload(before)
	payload.Thumbnail = &url
	if err := saveEdit(ctx, payload); err != nil {
		return "", "", fmt.Errorf("edit: %w", err)
	}
	after, err := fetchLivePost(ctx, username, slug)
	if err != nil {
		return "", "", fmt.Errorf("verify: %w", err)
	}
	if after.Title != before.Title {
		return "", "", errors.New("verify: title changed after the edit — check the post on Velog")
	}
	if err := verifyIntact(before, after); err != nil {
		return "", "", err
	}
	if after.Thumbnail == nil || *after.Thumbnail != url {
		return "", "", errors.New("verify: thumbnail was not applied")
	}
	return "SET", url, nil
}

// runSetThumbnail is the `velog-mcp-go set-thumbnail` subcommand: one JSON line on stdout.
func runSetThumbnail(args []string) int {
	fs := flag.NewFlagSet("set-thumbnail", flag.ContinueOnError)
	username := fs.String("username", "", "Velog username (without @)")
	slug := fs.String("slug", "", "post url_slug")
	image := fs.String("image", "", "local image file")
	replace := fs.Bool("replace", false, "replace an existing thumbnail instead of skipping")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *username == "" || *slug == "" || *image == "" {
		fmt.Fprintln(os.Stderr, "usage: velog-mcp-go set-thumbnail --username U --slug S --image PATH")
		return 2
	}
	status, url, err := setThumbnail(context.Background(), *username, *slug, *image, *replace)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[velog-mcp] set-thumbnail failed: %v\n", err)
		return 1
	}
	out, _ := json.Marshal(map[string]string{"status": status, "url": url})
	fmt.Println(string(out))
	return 0
}

// runSetTitle is the `velog-mcp-go set-title` subcommand: one JSON line on stdout.
func runSetTitle(args []string) int {
	fs := flag.NewFlagSet("set-title", flag.ContinueOnError)
	username := fs.String("username", "", "Velog username (without @)")
	slug := fs.String("slug", "", "post url_slug")
	title := fs.String("title", "", "new title")
	expectOld := fs.String("expect-old", "", "refuse unless the current title is exactly this")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *username == "" || *slug == "" || *title == "" {
		fmt.Fprintln(os.Stderr, "usage: velog-mcp-go set-title --username U --slug S --title NEW [--expect-old OLD]")
		return 2
	}
	status, err := setTitle(context.Background(), *username, *slug, *title, *expectOld)
	if err != nil {
		fmt.Fprintf(os.Stderr, "[velog-mcp] set-title failed: %v\n", err)
		return 1
	}
	out, _ := json.Marshal(map[string]string{"status": status})
	fmt.Println(string(out))
	return 0
}
