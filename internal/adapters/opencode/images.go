package opencode

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

type attachment struct{ Mime, URI, URL, Data string }

// Only archive embedded bytes. Never follow a workspace path or network URL.
// For media: references keep the original URI and return the verified blobs
// so the caller can embed them in the same archive message in a single JSON
// marshal pass, avoiding re-decoding msg.Content.
func (m messageDoc) attachImages(ctx context.Context, tx *sql.Tx, msg *canon.Message) ([][]byte, error) {
	var media [][]byte
	add := func(f attachment, path string) error {
		switch f.Mime {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			return nil
		}
		prefix := "data:" + f.Mime + ";base64,"
		switch {
		case f.Data != "":
			path += "/data"
		case strings.HasPrefix(f.URL, prefix):
			path += "/url"
		case strings.HasPrefix(f.URI, prefix):
			path += "/uri"
		case tx != nil && strings.HasPrefix(f.URI, "media:"):
			hash := strings.TrimPrefix(f.URI, "media:")
			var data []byte
			err := tx.QueryRowContext(ctx, "SELECT data FROM blob WHERE hash=? AND mime=?", hash, f.Mime).Scan(&data)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if fmt.Sprintf("%x", sha256.Sum256(data)) != hash {
				return nil
			}
			path = fmt.Sprintf("/ccpeekMedia/%d", len(media))
			media = append(media, data)
		default:
			return nil
		}
		msg.Images = append(msg.Images, canon.ImageRef{MediaType: f.Mime, Pointer: path})
		return nil
	}
	for i, f := range m.Files {
		if err := add(f, fmt.Sprintf("/files/%d", i)); err != nil {
			return nil, err
		}
	}
	for i, p := range m.Parts {
		switch p.Type {
		case "file":
			if err := add(p.attachment, fmt.Sprintf("/parts/%d", i)); err != nil {
				return nil, err
			}
		case "tool":
			st := p.State
			if st == nil {
				continue
			}
			for j, f := range st.Attachments {
				if err := add(f, fmt.Sprintf("/parts/%d/state/attachments/%d", i, j)); err != nil {
					return nil, err
				}
			}
			for j, c := range st.Content {
				if c.Type == "file" {
					if err := add(c.attachment, fmt.Sprintf("/parts/%d/state/content/%d", i, j)); err != nil {
						return nil, err
					}
				}
			}
		}
	}
	return media, nil
}
