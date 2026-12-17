package secrets

import (
	"context"
	"fmt"
	"strings"
)

// scannedMsg records what detectSessionMessages already fed into the detector
// for one message seq so detectSessionTools can skip redundant regex passes
// over tool inputs, commands, and result excerpts already contained verbatim
// in the session's scanned messages.
type scannedMsg struct {
	rawJSON     string
	wasJSON     bool
	scannedText string
}

// Some agents store tool events separately from conversation messages. Scan
// their full arguments/results too, with findings anchored to the issuing
// turn. A secret the messages already showed (inMessages: rule and
// secret) is not reported again: for Claude, a tool row only repeats an
// excerpt of a result its message holds in full.
func (sc *Scanner) detectSessionTools(ctx context.Context, id int64, key string, from int, out []Finding, inMessages map[string]bool, covered map[int]scannedMsg) ([]Finding, error) {
	seen := map[string]bool{}
	findingKey := func(f Finding) string { return fmt.Sprintf("%s/%d/%s", f.RuleID, f.Line, f.MatchRedacted) }
	unique := out[:0]
	for _, f := range out {
		k := findingKey(f)
		if !seen[k] {
			unique = append(unique, f)
			seen[k] = true
		}
	}
	out = unique
	last := -1
	for {
		rows, err := sc.store.ReadDB().QueryContext(ctx, `SELECT seq,message_seq,input_json,result_excerpt,result_content,command FROM tool_calls WHERE session_id=? AND message_seq>=? AND seq>? ORDER BY seq LIMIT ?`, id, from, last, scanBatchSize)
		if err != nil {
			return nil, err
		}
		type tool struct {
			seq, msg int
			text     string
		}
		var batch []tool
		batchBytes := 0
		var sb strings.Builder
		for rows.Next() {
			var t tool
			var input, excerpt, result, command string
			if err := rows.Scan(&t.seq, &t.msg, &input, &excerpt, &result, &command); err != nil {
				rows.Close()
				return nil, err
			}
			msgCov := covered[t.msg]

			sb.Reset()
			if len(input) > 2 && !(msgCov.wasJSON && strings.HasPrefix(input, "{") && strings.Contains(msgCov.rawJSON, input)) {
				if unescaped, ok := unescapeJSONText(input); ok {
					sb.WriteString(unescaped)
				} else {
					sb.WriteString(stripMedia(input))
				}
			}
			if result != "" && !textInNearbyMessages(covered, t.msg, result) {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(stripMedia(result))
			}
			if excerpt != "" && (result == "" || !strings.Contains(result, excerpt)) && !textInNearbyMessages(covered, t.msg, excerpt) {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(stripMedia(excerpt))
			}
			if command != "" && (msgCov.scannedText == "" || !strings.Contains(msgCov.scannedText, command)) && !strings.Contains(sb.String(), command) {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(stripMedia(command))
			}
			t.text = sb.String()
			batch = append(batch, t)
			batchBytes += len(t.text)
			if batchBytes >= scanBatchBytes {
				break
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			return out, nil
		}
		for _, t := range batch {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if len(t.text) < 8 {
				continue
			}
			for _, g := range sc.detector.DetectString(t.text) {
				if inMessages[g.RuleID+"\x00"+g.Secret] {
					continue
				}
				f := Finding{RuleID: g.RuleID, Description: g.Description, EntityType: "message", NaturalKey: key, MatchRedacted: redact(g.Secret), Line: t.msg}
				k := findingKey(f)
				if !seen[k] {
					out = append(out, f)
					seen[k] = true
				}
			}
		}
		last = batch[len(batch)-1].seq
	}
}

// textInNearbyMessages reports whether s is already contained verbatim in the
// scanned text of the issuing message or the two following messages (where
// Claude, Pi, Antigravity, and OpenCode store paired tool_result blocks).
func textInNearbyMessages(covered map[int]scannedMsg, msgSeq int, s string) bool {
	for delta := 0; delta <= 2; delta++ {
		if m, ok := covered[msgSeq+delta]; ok && m.scannedText != "" && strings.Contains(m.scannedText, s) {
			return true
		}
	}
	return false
}
