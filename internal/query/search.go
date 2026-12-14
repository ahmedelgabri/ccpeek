package query

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// SearchHit is one result of the `search` op. Message hits resolve to
// their session (SessionID + Seq anchor); artifact hits carry their own
// locator instead — Agent + DocType (the artifact kind) + Artifact (the
// name) address the artifact page directly, with no pretense of one
// canonical session.
type SearchHit struct {
	DocType   string `json:"docType"` // message | plan | todo_list | …
	Agent     string `json:"agent"`
	SessionID string `json:"sessionId,omitempty"` // external id when resolvable
	Seq       int    `json:"seq,omitempty"`       // message anchor within the session
	Artifact  string `json:"artifact,omitempty"`  // artifact name for sidecar hits
	Title     string `json:"title,omitempty"`
	Snippet   string `json:"snippet"`
	ToolSeq   *int   `json:"toolSeq,omitempty"`
}

// SearchFilter narrows the search op.
type SearchFilter struct {
	Agent   string
	Scope   string
	Project string
	Limit   int
}

// Snippet match delimiters. FTS5 wraps matched terms in these, and the
// caller splits on them to mark the hit.
//
// They are control characters, not brackets. With '[' and ']' the
// delimiters were indistinguishable from brackets in the CONTENT, and the
// corpus is source code and agent transcripts: a hit inside a markdown
// link, a slice expression, a JSON array or a log prefix produced stray
// and unbalanced marks. U+0002/U+0003 cannot occur in indexed text.
const (
	SnippetOpen  = "\x02"
	SnippetClose = "\x03"
)

type FindResults struct {
	Hits   []SearchHit    `json:"hits"`
	Counts map[string]int `json:"counts"`
}

// The two FTS ranks and tool timestamps aren't comparable. Interleave
// independent rankings so even a frequent term surfaces every source.
func (s *Service) Find(ctx context.Context, q string, f SearchFilter) (FindResults, error) {
	out := FindResults{Hits: []SearchHit{}, Counts: map[string]int{}}
	f.Limit = SearchLimit.Max
	var groups [][]SearchHit
	for _, scope := range []string{"message", "command", "file", "artifact"} {
		f.Scope = scope
		var count int
		hits, err := s.search(ctx, q, f, &count)
		if err != nil {
			return FindResults{}, err
		}
		out.Counts[scope] = count
		groups = append(groups, hits)
	}
	for i := range f.Limit {
		for _, hits := range groups {
			if i < len(hits) {
				out.Hits = append(out.Hits, hits[i])
			}
		}
	}
	return out, nil
}

// Search runs full-text search across everything indexed.
func (s *Service) Search(ctx context.Context, q string, f SearchFilter) ([]SearchHit, error) {
	return s.search(ctx, q, f, nil)
}

func (s *Service) search(ctx context.Context, q string, f SearchFilter, count *int) ([]SearchHit, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return nil, nil
	}
	if err := SearchLimit.apply(&f.Limit); err != nil {
		return nil, err
	}

	where := ""
	args := []any{ftsQuery(q)}
	switch f.Scope {
	case "command", "file":
		return s.searchToolText(ctx, q, f, count)
	case "message":
		where = " AND d.session_id IS NOT NULL"
	case "artifact":
		where = " AND d.artifact_id IS NOT NULL"
	case "":
	default:
		return nil, fmt.Errorf("%w: unknown search scope %q", ErrBadRequest, f.Scope)
	}
	if f.Project != "" {
		where += ` AND (instr(lower(se.cwd),lower(?))>0 OR EXISTS (
			SELECT 1 FROM artifact_sessions x JOIN sessions src ON src.id=x.session_id
			WHERE x.artifact_id=d.artifact_id AND instr(lower(src.cwd),lower(?))>0))`
		args = append(args, f.Project, f.Project)
	}
	if f.Agent != "" {
		where += ` AND COALESCE(sa.slug, aa.slug) = ?`
		args = append(args, f.Agent)
	}
	from := `
		FROM search_fts
		JOIN search_docs d ON d.id = search_fts.rowid
		LEFT JOIN sessions se ON se.id = d.session_id
		LEFT JOIN agents sa ON sa.id = se.agent_id
		LEFT JOIN artifacts ar ON ar.id = d.artifact_id
		LEFT JOIN agents aa ON aa.id = ar.agent_id
 WHERE search_fts MATCH ?` + where
	if count != nil {
		if err := s.store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) "+from, args...).Scan(count); err != nil {
			return nil, err
		}
	}
	args = append(args, f.Limit)
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT d.doc_type, COALESCE(sa.slug, aa.slug, ''),
		       COALESCE(se.external_id, ''), d.seq,
		       COALESCE(ar.name, ''), d.title,
		       snippet(search_fts, 0, char(2), char(3), '…', 12)
`+from+` ORDER BY rank LIMIT ?`, args...)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()

	var out []SearchHit
	for rows.Next() {
		var h SearchHit
		var sessionID, artifact sql.NullString
		if err := rows.Scan(&h.DocType, &h.Agent, &sessionID, &h.Seq,
			&artifact, &h.Title, &h.Snippet); err != nil {
			return nil, err
		}
		h.SessionID = sessionID.String
		h.Artifact = artifact.String
		out = append(out, h)
	}
	return out, rows.Err()
}

// File paths and commands are not FTS documents. Match the literal text
// (including punctuation) and return only a window around the first hit.
func (s *Service) searchToolText(ctx context.Context, q string, f SearchFilter, count *int) ([]SearchHit, error) {
	column := "tc.file_path"
	if f.Scope == "command" {
		column = "tc.command"
	}
	total := "0"
	if count != nil {
		total = "COUNT(*) OVER()"
	}
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		WITH hits AS (
		SELECT a.slug,se.external_id,se.title,tc.message_seq,tc.seq,`+total+` AS total,`+column+` AS body,
			instr(lower(`+column+`),lower(?1)) AS pos
		FROM tool_calls tc JOIN sessions se ON tc.session_id=se.id JOIN agents a ON a.id=se.agent_id
		WHERE (?2='' OR a.slug=?2) AND (?3='' OR instr(lower(se.cwd),lower(?3))>0)
		  AND instr(lower(`+column+`),lower(?1))>0
		ORDER BY tc.started_at DESC,tc.id DESC LIMIT ?4
		)
		SELECT slug,external_id,title,message_seq,seq,total,
			substr(body,max(1,pos-60),min(60,pos-1)) || char(2) ||
			substr(body,pos,length(?1)) || char(3) || substr(body,pos+length(?1),90)
		FROM hits`, q, f.Agent, f.Project, f.Limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SearchHit
	for rows.Next() {
		h := SearchHit{DocType: f.Scope}
		var n int
		if err := rows.Scan(&h.Agent, &h.SessionID, &h.Title, &h.Seq, &h.ToolSeq, &n, &h.Snippet); err != nil {
			return nil, err
		}
		if count != nil {
			*count = n
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ftsQuery quotes user input as FTS5 phrases per term, preventing syntax
// errors from raw MATCH operators.
func ftsQuery(q string) string {
	terms := strings.Fields(q)
	for i, t := range terms {
		terms[i] = `"` + strings.ReplaceAll(t, `"`, `""`) + `"`
	}
	return strings.Join(terms, " ")
}
