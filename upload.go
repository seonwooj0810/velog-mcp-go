package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const defaultUploadEndpoint = "https://v3.velog.io/api/files/v3/upload"

var (
	uploadEndpoint = getenv("VELOG_UPLOAD_ENDPOINT", defaultUploadEndpoint)
	// A var so tests can lower it.
	maxUploadBytes int64 = 10 << 20
)

// Only these types are uploaded. The type is detected from the file's bytes, not its name, so
// a text file renamed to .png (a secret, say) is refused instead of being published to the CDN.
var uploadableTypes = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

type uploadImageInput struct {
	Path  string `json:"path" jsonschema:"Absolute path of a local image file (png, jpeg, gif or webp, up to 10MB)."`
	Alt   string `json:"alt,omitempty" jsonschema:"Alt text for the returned markdown. Defaults to the file name."`
	Type  string `json:"type,omitempty" jsonschema:"Upload kind: post (default) or profile."`
	RefID string `json:"ref_id,omitempty" jsonschema:"Id of an existing post (a draft is fine) the image belongs to. Velog answers 403 without it, so create a draft with velog_write_post first."`
}

// uploadImage sends the file to Velog's image endpoint and returns the CDN URL.
func uploadImage(ctx context.Context, in uploadImageInput) (string, error) {
	if in.Path == "" {
		return "", errors.New("path is required")
	}
	kind := in.Type
	if kind == "" {
		kind = "post"
	}
	if kind != "post" && kind != "profile" {
		return "", fmt.Errorf("type must be post or profile, got %q", kind)
	}

	info, err := os.Stat(in.Path)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", in.Path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", in.Path)
	}
	if info.Size() == 0 || info.Size() > maxUploadBytes {
		return "", fmt.Errorf("file size must be between 1 byte and %d bytes, got %d", maxUploadBytes, info.Size())
	}
	data, err := os.ReadFile(in.Path)
	if err != nil {
		return "", err
	}
	mime := http.DetectContentType(data)
	if !uploadableTypes[mime] {
		return "", fmt.Errorf("%s is not a supported image (png, jpeg, gif, webp); detected %s", in.Path, mime)
	}

	tokenMu.Lock()
	at, rt := accessToken, refreshToken
	tokenMu.Unlock()
	if at == "" && rt == "" {
		return "", errors.New("VELOG_ACCESS_TOKEN (or VELOG_REFRESH_TOKEN) is not set. Add it to the MCP server env to use authenticated tools.")
	}

	var body bytes.Buffer
	w := multipart.NewWriter(&body)
	part, err := w.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {fmt.Sprintf(`form-data; name="image"; filename=%q`, filepath.Base(in.Path))},
		"Content-Type":        {mime},
	})
	if err != nil {
		return "", err
	}
	if _, err := part.Write(data); err != nil {
		return "", err
	}
	if err := w.WriteField("type", kind); err != nil {
		return "", err
	}
	if in.RefID != "" {
		if err := w.WriteField("ref_id", in.RefID); err != nil {
			return "", err
		}
	}
	if err := w.Close(); err != nil {
		return "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadEndpoint, &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	if at != "" {
		req.AddCookie(&http.Cookie{Name: "access_token", Value: at})
	}
	if rt != "" {
		req.AddCookie(&http.Cookie{Name: "refresh_token", Value: rt})
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	absorbRefreshedTokens(resp)

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(raw))
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return "", fmt.Errorf("Velog upload HTTP %d: %s", resp.StatusCode, msg)
	}
	var parsed struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Path == "" {
		return "", fmt.Errorf("unexpected upload response: %.200s", string(raw))
	}
	return parsed.Path, nil
}

func uploadImageHandler(ctx context.Context, req *mcp.CallToolRequest, in uploadImageInput) (*mcp.CallToolResult, any, error) {
	url, err := uploadImage(ctx, in)
	if err != nil {
		return nil, nil, err
	}
	alt := in.Alt
	if alt == "" {
		alt = strings.TrimSuffix(filepath.Base(in.Path), filepath.Ext(in.Path))
	}
	res, err := jsonText(map[string]string{"url": url, "markdown": fmt.Sprintf("![%s](%s)", alt, url)})
	return res, nil, err
}
