package query

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/db"
	"golang.org/x/sync/errgroup"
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
	out := FindResults{
		Hits:   []SearchHit{},
		Counts: map[string]int{"message": 0, "command": 0, "file": 0, "artifact": 0},
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return out, nil
	}
	f.Limit = SearchLimit.Max

	var (
		msgCount, artCount, cmdCount, fileCount int
		msgHits, artHits, cmdHits, fileHits     []SearchHit
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		mc, ac, err := s.countFTS(gctx, q, f)
		if err != nil {
			return err
		}
		msgCount, artCount = mc, ac
		if mc == 0 && ac == 0 {
			return nil
		}
		fg, fctx := errgroup.WithContext(gctx)
		if mc > 0 {
			fg.Go(func() error {
				mf := f
				mf.Scope = "message"
				hits, err := s.search(fctx, q, mf, nil)
				if err != nil {
					return err
				}
				msgHits = hits
				return nil
			})
		}
		if ac > 0 {
			fg.Go(func() error {
				af := f
				af.Scope = "artifact"
				hits, err := s.search(fctx, q, af, nil)
				if err != nil {
					return err
				}
				artHits = hits
				return nil
			})
		}
		return fg.Wait()
	})
	g.Go(func() error {
		cf := f
		cf.Scope = "command"
		hits, err := s.searchToolText(gctx, q, cf, &cmdCount)
		if err != nil {
			return err
		}
		cmdHits = hits
		return nil
	})
	g.Go(func() error {
		ff := f
		ff.Scope = "file"
		hits, err := s.searchToolText(gctx, q, ff, &fileCount)
		if err != nil {
			return err
		}
		fileHits = hits
		return nil
	})
	if err := g.Wait(); err != nil {
		return FindResults{}, err
	}
	out.Counts["message"] = msgCount
	out.Counts["artifact"] = artCount
	out.Counts["command"] = cmdCount
	out.Counts["file"] = fileCount

	groups := [][]SearchHit{msgHits, cmdHits, fileHits, artHits}
	for i := range f.Limit {
		for _, hits := range groups {
			if i < len(hits) {
				out.Hits = append(out.Hits, hits[i])
			}
		}
	}
	return out, nil
}

// countFTS computes message and artifact FTS match counts in a single pass,
// omitting the session/artifact/agent joins when neither filter needs them.
func (s *Service) countFTS(ctx context.Context, q string, f SearchFilter) (messages, artifacts int, err error) {
	from := `
		FROM search_fts
		JOIN search_docs d ON d.id = search_fts.rowid`
	where := ` WHERE search_fts MATCH ?`
	args := []any{ftsQuery(q)}
	if f.Agent != "" || f.Project != "" {
		from += `
		LEFT JOIN sessions se ON se.id = d.session_id
		LEFT JOIN agents sa ON sa.id = se.agent_id
		LEFT JOIN artifacts ar ON ar.id = d.artifact_id
		LEFT JOIN agents aa ON aa.id = ar.agent_id`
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
	err = s.store.ReadDB().QueryRowContext(ctx, `
		SELECT COALESCE(SUM(CASE WHEN d.session_id IS NOT NULL THEN 1 ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN d.artifact_id IS NOT NULL THEN 1 ELSE 0 END), 0)`+from+where,
		args...).Scan(&messages, &artifacts)
	return messages, artifacts, err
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

	switch f.Scope {
	case "command", "file":
		return s.searchToolText(ctx, q, f, count)
	case "message", "artifact", "":
	default:
		return nil, fmt.Errorf("%w: unknown search scope %q", ErrBadRequest, f.Scope)
	}

	args := []any{ftsQuery(q)}
	var joins, selectExpr, where string
	switch f.Scope {
	case "message":
		joins = `
		JOIN sessions se ON se.id = d.session_id
		JOIN agents sa ON sa.id = se.agent_id`
		selectExpr = `d.doc_type, sa.slug, se.external_id, d.seq, '', d.title`
		where = ` AND d.session_id IS NOT NULL`
		if f.Project != "" {
			where += ` AND instr(lower(se.cwd),lower(?))>0`
			args = append(args, f.Project)
		}
		if f.Agent != "" {
			where += ` AND sa.slug = ?`
			args = append(args, f.Agent)
		}
	case "artifact":
		joins = `
		JOIN artifacts ar ON ar.id = d.artifact_id
		JOIN agents aa ON aa.id = ar.agent_id`
		selectExpr = `d.doc_type, aa.slug, '', d.seq, ar.name, d.title`
		where = ` AND d.artifact_id IS NOT NULL`
		if f.Project != "" {
			where += ` AND EXISTS (
			SELECT 1 FROM artifact_sessions x JOIN sessions src ON src.id=x.session_id
			WHERE x.artifact_id=d.artifact_id AND instr(lower(src.cwd),lower(?))>0)`
			args = append(args, f.Project)
		}
		if f.Agent != "" {
			where += ` AND aa.slug = ?`
			args = append(args, f.Agent)
		}
	default:
		joins = `
		LEFT JOIN sessions se ON se.id = d.session_id
		LEFT JOIN agents sa ON sa.id = se.agent_id
		LEFT JOIN artifacts ar ON ar.id = d.artifact_id
		LEFT JOIN agents aa ON aa.id = ar.agent_id`
		selectExpr = `d.doc_type, COALESCE(sa.slug, aa.slug, ''), COALESCE(se.external_id, ''), d.seq, COALESCE(ar.name, ''), d.title`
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
	}

	from := `
		FROM search_fts
		JOIN search_docs d ON d.id = search_fts.rowid` + joins + `
 WHERE search_fts MATCH ?` + where
	if count != nil {
		if err := s.store.ReadDB().QueryRowContext(ctx, "SELECT COUNT(*) "+from, args...).Scan(count); err != nil {
			return nil, err
		}
	}
	args = append(args, f.Limit)
	rows, err := s.store.ReadDB().QueryContext(ctx, `
		SELECT `+selectExpr+`,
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
	scopePred := "tc.file_path <> ''"
	indexHint := " INDEXED BY " + db.IdxToolCallsFile
	if f.Scope == "command" {
		column = "tc.command"
		scopePred = "tc.kind = 'shell' AND tc.command <> ''"
		indexHint = " INDEXED BY " + db.IdxToolCallsShellCmd
	}
	total := "0"
	if count != nil {
		total = "COUNT(*) OVER()"
	}

	var querySQL string
	args := []any{q}
	if f.Agent == "" && f.Project == "" {
		// Defer joining sessions and agents until after LIMIT so scans over
		// covering idx_tool_calls_shell_cmd / idx_tool_calls_file never touch
		// the tool_calls table heap (input_json/old_text/new_text/result_content).
		args = append(args, f.Limit)
		querySQL = `
		WITH hits AS (
		SELECT tc.id, tc.started_at, tc.session_id, tc.message_seq, tc.seq, ` + total + ` AS total, ` + column + ` AS body,
			instr(lower(` + column + `), lower(?1)) AS pos
		FROM tool_calls tc` + indexHint + `
		WHERE ` + scopePred + ` AND instr(lower(` + column + `), lower(?1)) > 0
		ORDER BY tc.started_at DESC, tc.id DESC LIMIT ?2
		)
		SELECT a.slug, se.external_id, se.title, h.message_seq, h.seq, h.total,
			substr(h.body, max(1, h.pos-60), min(60, h.pos-1)) || char(2) ||
			substr(h.body, h.pos, length(?1)) || char(3) || substr(h.body, h.pos+length(?1), 90)
		FROM hits h
		JOIN sessions se ON se.id = h.session_id
		JOIN agents a ON a.id = se.agent_id
		ORDER BY h.started_at DESC, h.id DESC`
	} else {
		where := scopePred + ` AND instr(lower(` + column + `), lower(?1)) > 0`
		if f.Agent != "" {
			args = append(args, f.Agent)
			where += fmt.Sprintf(" AND a.slug = ?%d", len(args))
		}
		if f.Project != "" {
			args = append(args, f.Project)
			where += fmt.Sprintf(" AND instr(lower(se.cwd), lower(?%d)) > 0", len(args))
		}
		args = append(args, f.Limit)
		limitParam := len(args)
		querySQL = fmt.Sprintf(`
		WITH hits AS (
		SELECT a.slug, se.external_id, se.title, tc.message_seq, tc.seq, %s AS total, %s AS body,
			instr(lower(%s), lower(?1)) AS pos
		FROM tool_calls tc
		JOIN sessions se ON tc.session_id = se.id
		JOIN agents a ON a.id = se.agent_id
		WHERE %s
		ORDER BY tc.started_at DESC, tc.id DESC LIMIT ?%d
		)
		SELECT slug, external_id, title, message_seq, seq, total,
			substr(body, max(1, pos-60), min(60, pos-1)) || char(2) ||
			substr(body, pos, length(?1)) || char(3) || substr(body, pos+length(?1), 90)
		FROM hits`, total, column, column, where, limitParam)
	}

	rows, err := s.store.ReadDB().QueryContext(ctx, querySQL, args...)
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
