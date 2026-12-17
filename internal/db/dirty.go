package db

func (w *Writer) markSessionDirty(id int64) error {
	if _, err := w.trackSession(id); err != nil {
		return err
	}
	if w.dirtySessions[id] {
		return nil
	}
	st, err := w.prepare(&w.stmtMarkDirty, `INSERT OR IGNORE INTO dirty_sessions(session_id) VALUES (?)`)
	if err != nil {
		return err
	}
	if _, err := st.ExecContext(w.ctx, id); err != nil {
		return err
	}
	if w.dirtySessions == nil {
		w.dirtySessions = make(map[int64]bool)
	}
	w.dirtySessions[id] = true
	return nil
}

func (w *Writer) markMessageDirty(id int64) error {
	var sessionID int64
	var seq int
	if err := w.tx.QueryRowContext(w.ctx, `SELECT session_id, seq FROM messages WHERE id=?`, id).Scan(&sessionID, &seq); err != nil {
		return err
	}
	if err := w.markSessionDirty(sessionID); err != nil {
		return err
	}
	return w.noteSessionSeq(sessionID, seq)
}
