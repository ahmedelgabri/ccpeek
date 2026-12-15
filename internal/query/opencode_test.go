package query

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/ahmedelgabri/ccpeek/internal/adapters/opencode"
	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

// The v2 projection stores type separately, and orders messages by seq and
// assistant content by ordinal. Both differ from the legacy ID ordering.
func TestOpenCodeProjection(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(root, "opencode.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	image := []byte("synthetic image")
	hash := fmt.Sprintf("%x", sha256.Sum256(image))
	for _, q := range []string{
		`PRAGMA journal_mode=WAL`, `PRAGMA wal_autocheckpoint=0`,
		`CREATE TABLE session(id TEXT PRIMARY KEY,title TEXT,directory TEXT,time_created INTEGER,time_updated INTEGER,parent_id TEXT)`,
		`CREATE TABLE message(id TEXT PRIMARY KEY,session_id TEXT,data TEXT)`,
		`CREATE TABLE part(id TEXT PRIMARY KEY,session_id TEXT,message_id TEXT,data TEXT)`,
		`INSERT INTO session VALUES('ses_demo','Old copy','/demo',1700000000000,1700000000000,NULL),('ses_old','Not migrated','/demo',1700000000000,1700000000000,NULL)`,
		`CREATE TABLE session_v2(id TEXT PRIMARY KEY,title TEXT,directory TEXT,time_created INTEGER,time_updated INTEGER,parent_id TEXT,fork_session_id TEXT)`,
		`CREATE TABLE session_message(id TEXT PRIMARY KEY,session_id TEXT,type TEXT,seq INTEGER,data TEXT)`,
		`CREATE TABLE session_part(session_id TEXT,message_id TEXT,ordinal INTEGER,data TEXT)`,
		`CREATE TABLE blob(hash TEXT PRIMARY KEY,mime TEXT,data BLOB)`,
		`INSERT INTO session_v2 VALUES('ses_demo','Check labels','/demo',1700000000000,1700000006000,NULL,NULL),('ses_child',NULL,'/demo',1700000001000,1700000003000,'ses_demo',NULL),('ses_fork','Another branch','/demo',1700000003000,1700000004000,NULL,'ses_demo')`,
		`INSERT INTO session_message VALUES
 ('msg_z','ses_demo','user',3,'{"time":{"created":1700000000000},"text":"Check this","files":[{"mime":"image/png","uri":"file:///not-an-image"},{"mime":"image/png","uri":"media:` + hash + `"}]}'),
 ('msg_a','ses_demo','assistant',9,'{"time":{"created":1700000001000},"content":[],"model":{"id":"demo","providerID":"local"},"cost":0.04,"tokens":{"input":123,"output":15,"reasoning":4,"cache":{"read":6,"write":2}}}'),
 ('msg_b','ses_demo','compaction',15,'{"status":"completed","reason":"auto","summary":"Labels checked","time":{"created":1700000003000}}'),
 ('msg_c','ses_demo','assistant',19,'{"time":{"created":1700000004000},"content":[],"error":{"type":"rate_limit","message":"slow down","status":429}}'),
 ('msg_d','ses_demo','idle',20,'{"time":{"created":1700000005000},"outcome":"failed","error":{"type":"rate_limit","message":"slow down"}}'),
 ('msg_e','ses_demo','shell',23,'{"time":{"created":1700000006000},"command":"pwd","exit":0,"status":"exited","output":{"output":"/demo"}}')`,
		`INSERT INTO session_part VALUES
 ('ses_demo','msg_a',2,'{"type":"tool","id":"call_1","name":"shell","time":{"created":1700000001100,"ran":1700000001300,"completed":1700000001800},"state":{"status":"completed","input":{"command":"check labels"},"content":[{"type":"text","text":"missing label"},{"type":"file","mime":"image/png","uri":"data:image/png;base64,QUJD"}],"metadata":{"exit":1}}}'),
 ('ses_demo','msg_a',0,'{"type":"reasoning","text":"Read the list"}'),
 ('ses_demo','msg_a',1,'{"type":"text","text":"Checking now."}')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO blob VALUES(?, 'image/png', ?)", hash, image); err != nil {
		t.Fatal(err)
	}
	s := ingestRoots(t, map[canon.AgentSlug][]string{opencode.Slug: {root}}, opencode.New())
	const agent, id = "opencode", "ses_demo"
	if _, err := s.Session(ctx, agent, "ses_old"); err != nil {
		t.Errorf("unmigrated session: %v", err)
	}
	msgs, err := s.Transcript(ctx, agent, id, TranscriptOptions{Timeline: true, Thinking: true})
	if err != nil || len(msgs) != 6 {
		t.Fatalf("transcript: %v, %d messages", err, len(msgs))
	}
	if msgs[0].Timeline.Type != "prompt" || msgs[0].Text != "Check this" || msgs[1].Thinking != "Read the list" || msgs[1].Model != "demo" || msgs[1].Text != "Checking now." || len(msgs[1].Timeline.Parts) != 3 || msgs[1].Timeline.Parts[2].Type != "call" {
		t.Errorf("conversation: %+v", msgs)
	}
	if msgs[2].Kind != "compaction" || msgs[2].Text != "Labels checked" || len(msgs[3].Timeline.Events) != 1 || len(msgs[4].Timeline.Events) != 0 || msgs[5].Timeline.Type != "command" || msgs[5].Text != "pwd" || msgs[5].Timeline.Context != "Exit 0\n/demo" {
		t.Errorf("boundaries: %+v", msgs[2:])
	}
	if mime, data, err := s.MessageImage(ctx, agent, id, 0, 0); err != nil || mime != "image/png" || string(data) != string(image) {
		t.Errorf("image: %q, %v", mime, err)
	}
	if _, data, err := s.MessageImage(ctx, agent, id, 1, 0); err != nil || string(data) != "ABC" || !msgs[1].Images[0].Result {
		t.Errorf("tool image: %v, %v", msgs[1].Images, err)
	}
	if len(msgs[0].Images) != 1 || msgs[0].Images[0].Result || msgs[0].Timeline.Context != "file · preview unavailable" {
		t.Errorf("user attachment: %+v", msgs[0].Timeline)
	}
	if call, err := s.SessionToolDetail(ctx, agent, id, 0); err != nil || call.Name != "shell" || call.MessageSeq != 1 || call.Status != "error" || call.Detail != "check labels" || call.DurationMs == nil || *call.DurationMs != 500 || call.ResultExcerpt != "missing label" {
		t.Errorf("tool: %+v, %v", call, err)
	}
	if detail, err := s.Session(ctx, agent, id); err != nil || len(detail.Subagents) != 1 || detail.Subagents[0].ID != "ses_child" || detail.Title != "Check labels" || detail.Tokens.Output != 19 || detail.CostUSD != 0.04 {
		t.Errorf("detail: %+v, %v", detail, err)
	}
	if points, err := s.Context(ctx, agent, id); err != nil || len(points.Points) != 1 || len(points.Compactions) != 1 {
		t.Errorf("context: %+v, %v", points, err)
	}
	if replay, err := s.Replay(ctx, agent, id); err != nil || len(replay) < 2 || replay[0].MessageSeq != 0 {
		t.Errorf("replay: %+v, %v", replay, err)
	}
}
