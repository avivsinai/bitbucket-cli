package pr

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/avivsinai/bitbucket-cli/pkg/bbcloud"
	"github.com/avivsinai/bitbucket-cli/pkg/cmdutil"
	"github.com/avivsinai/bitbucket-cli/pkg/httpx"
)

type commentImage struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func openCommentImage(path string) (*os.File, string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%q is not a regular file", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", err
	}
	var header [512]byte
	n, err := file.ReadAt(header[:], 0)
	if err != nil && err != io.EOF {
		_ = file.Close()
		return nil, "", err
	}
	ext := map[string]string{"image/png": ".png", "image/jpeg": ".jpg", "image/gif": ".gif", "image/webp": ".webp"}[http.DetectContentType(header[:n])]
	if ext == "" {
		_ = file.Close()
		return nil, "", fmt.Errorf("%q is not a PNG, JPEG, GIF or WebP image", path)
	}
	return file, ext, nil
}

// A lost response or gateway error can follow a successful write. Only
// treat an explicit client error (other than a timeout) as a rejection.
func writeRejected(err error) bool {
	var response *httpx.HTTPError
	return errors.As(err, &response) && response.StatusCode >= 400 &&
		response.StatusCode < 500 && response.StatusCode != http.StatusRequestTimeout
}

func commentWithImages(cmd *cobra.Command, out io.Writer, client *bbcloud.Client, workspace, repo string, id int, comment bbcloud.CommentOptions, paths []string) error {
	// Keep the validated files open so the uploads read the same files.
	files := make([]*os.File, len(paths))
	images := make([]commentImage, len(paths))
	for i, path := range paths {
		file, ext, err := openCommentImage(path)
		if err != nil {
			return fmt.Errorf("validate --attach: %w", err)
		}
		defer func() { _ = file.Close() }()
		files[i] = file
		name := fmt.Sprintf("pr-%d-%s%s", id, rand.Text(), ext)
		images[i] = commentImage{Name: name, URL: bbcloud.DownloadURL(workspace, repo, name)}
	}

	// Evaluate templates and jq before any writes to Bitbucket. Only emit
	// the prepared result once the comment has been published.
	var result bytes.Buffer
	if err := cmdutil.WriteOutput(cmd, &result, struct {
		ID          int            `json:"pull_request_id" yaml:"pull_request_id"`
		Attachments []commentImage `json:"attachments"`
	}{id, images}, func() error {
		_, err := fmt.Fprintf(&result, "✓ Commented on pull request #%d\n", id)
		return err
	}); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(cmd.Context(), 5*time.Minute)
	defer cancel()
	var uploaded []string
	failure := func(err error) error {
		if len(uploaded) == 0 {
			return err
		}
		return fmt.Errorf("%w\nFiles already uploaded to Downloads:\n%s", err, strings.Join(uploaded, "\n"))
	}
	escape := strings.NewReplacer("\\", "\\\\", "[", "\\[", "]", "\\]", "\r", " ", "\n", " ", "`", "\\`")
	var body strings.Builder
	body.WriteString(comment.Text)
	for i, img := range images {
		if err := client.UploadDownload(ctx, workspace, repo, img.Name, files[i]); err != nil {
			if writeRejected(err) {
				return failure(fmt.Errorf("upload %q rejected: %w", paths[i], err))
			}
			return failure(fmt.Errorf("upload %q: outcome unknown: %w\nCheck Downloads before retrying: %s", paths[i], err, img.URL))
		}
		uploaded = append(uploaded, img.URL)
		fmt.Fprintf(&body, "\n\n![%s](%s)", escape.Replace(filepath.Base(paths[i])), img.URL)
	}
	comment.Text = body.String()
	if err := client.CommentPullRequest(ctx, workspace, repo, id, comment); err != nil {
		var threadErr *bbcloud.CommentThreadError
		switch {
		case errors.As(err, &threadErr):
			return failure(err)
		case writeRejected(err):
			return failure(fmt.Errorf("comment rejected: %w", err))
		default:
			return failure(fmt.Errorf("comment outcome unknown: %w\nCheck pull request #%d before retrying", err, id))
		}
	}
	if _, err := result.WriteTo(out); err != nil {
		return failure(fmt.Errorf("comment posted but writing output failed: %w", err))
	}
	return nil
}
