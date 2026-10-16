package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// resavePayload rebuilds the editPost input from a live post exactly as read. Callers change only
// what they mean to. Thumbnail and series are carried over: dropping them would silently remove them.
func resavePayload(p *livePost) writePostPayload {
	tags := p.Tags
	if tags == nil {
		tags = []string{}
	}
	payload := writePostPayload{
		ID: p.ID, Title: p.Title, Body: p.Body, Tags: tags,
		IsPrivate: p.IsPrivate, IsTemp: false, IsMarkdown: true, URLSlug: p.URLSlug, Meta: map[string]any{},
	}
	if p.Thumbnail != nil && *p.Thumbnail != "" {
		t := *p.Thumbnail
		payload.Thumbnail = &t
	}
	if p.ShortDescription != "" {
		payload.Meta["short_description"] = p.ShortDescription
	}
	if p.Series != nil && p.Series.ID != "" {
		id := p.Series.ID
		payload.SeriesID = &id
	}
	return payload
}

func saveEdit(ctx context.Context, payload writePostPayload) error {
	_, err := velogRequest(ctx,
		`mutation EditPost($input: EditPostInput!) {
		   editPost(input: $input) { id url_slug }
		 }`,
		map[string]any{"input": payload}, true)
	return err
}

// verifyIntact proves a re-save left everything except the title and thumbnail alone. A changed
// slug would break every existing link; a changed release time would reorder the blog.
func verifyIntact(before, after *livePost) error {
	switch {
	case after.Body != before.Body:
		return errors.New("verify: body changed after the edit — check the post on Velog")
	case after.URLSlug != before.URLSlug:
		return fmt.Errorf("verify: url_slug changed from %q to %q — check the post on Velog", before.URLSlug, after.URLSlug)
	case after.ReleasedAt != before.ReleasedAt:
		return errors.New("verify: released_at changed after the edit")
	case after.IsPrivate != before.IsPrivate:
		return errors.New("verify: visibility changed after the edit")
	case !slices.Equal(after.Tags, before.Tags):
		return errors.New("verify: tags changed after the edit")
	}
	return nil
}

func thumbnailValue(p *livePost) string {
	if p.Thumbnail == nil {
		return ""
	}
	return *p.Thumbnail
}

// setTitle changes only the title of a published post. expectOld, when set, refuses to overwrite a
// title that was edited since the proposal was made.
func setTitle(ctx context.Context, username, slug, newTitle, expectOld string) (string, error) {
	if newTitle == "" {
		return "", errors.New("title is empty")
	}
	before, err := fetchLivePost(ctx, username, slug)
	if err != nil {
		return "", err
	}
	if before.IsTemp {
		return "", errors.New("post is an unpublished draft; refusing to touch it")
	}
	if before.Title == newTitle {
		return "SKIPPED", nil
	}
	if expectOld != "" && before.Title != expectOld {
		return "", fmt.Errorf("current title %q differs from the expected one", before.Title)
	}
	payload := resavePayload(before)
	payload.Title = newTitle
	if err := saveEdit(ctx, payload); err != nil {
		return "", fmt.Errorf("edit: %w", err)
	}
	after, err := fetchLivePost(ctx, username, slug)
	if err != nil {
		return "", fmt.Errorf("verify: %w", err)
	}
	if after.Title != newTitle {
		return "", errors.New("verify: title was not applied")
	}
	if thumbnailValue(after) != thumbnailValue(before) {
		return "", errors.New("verify: thumbnail changed after the edit")
	}
	if err := verifyIntact(before, after); err != nil {
		return "", err
	}
	return "SET", nil
}
