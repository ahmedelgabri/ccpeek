package opencode

import (
	"cmp"
	"encoding/json"
	"strings"

	"github.com/ahmedelgabri/ccpeek/internal/canon"
)

type messageError struct {
	Type, Message, Name string
	Data                struct{ Message string }
}

// v2 keeps the message type in its own column. Legacy user messages can
// contain a compaction request or a synthetic continuation, not a prompt.
func (m messageDoc) classify(msg *canon.Message) {
	switch m.Type {
	case "assistant":
		msg.Role = canon.RoleAssistant
	case "user":
		msg.Role, msg.Text = canon.RoleUser, m.Text
	case "model-switched":
		msg.Role, msg.Kind, msg.Text = canon.RoleSystem, canon.KindModelChange, msg.Model
	case "shell":
		msg.Role, msg.Text = "bashExecution", m.Command
	case "compaction":
		msg.Role, msg.Kind = canon.RoleSystem, canon.KindInfo
		msg.Text = "Compaction " + m.Status
		if m.Status == "completed" {
			msg.Role, msg.Kind = canon.RoleAssistant, canon.KindCompaction
			_ = json.Unmarshal(m.Summary, &msg.Text)
		}
	case "idle":
		msg.Role, msg.Kind, msg.Text = canon.RoleSystem, canon.KindInfo, "Turn "+m.Outcome
	case "":
		if msg.Role == canon.RoleAssistant && string(m.Summary) == "true" && m.Error == nil {
			msg.Kind = canon.KindCompaction
		}
		if msg.Role != canon.RoleUser {
			return
		}
		var prompt []string
		var synthetic, request, file bool
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				if p.Synthetic {
					synthetic = true
				} else if strings.TrimSpace(p.Text) != "" {
					prompt = append(prompt, p.Text)
				}
			case "compaction":
				request = true
			case "file":
				file = true
			}
		}
		if len(prompt) > 0 || file {
			msg.Text = strings.Join(prompt, "\n")
		} else if request || synthetic {
			msg.Role = canon.RoleSystem
			if request {
				msg.Text = "Compaction requested"
			}
		}
	default:
		msg.Role, msg.Text = canon.RoleSystem, cmp.Or(m.Text, m.Type)
	}
}

func (m messageDoc) event(msg canon.Message, stepError *messageError) (canon.SessionEvent, bool) {
	ev := canon.SessionEvent{SessionExternalID: msg.SessionExternalID, MessageSeq: msg.Seq, At: msg.CreatedAt}
	switch {
	case msg.Kind == canon.KindCompaction:
		ev.Kind, ev.Label = canon.EventCompaction, m.Reason
	case m.Type == "idle" && m.Outcome == "interrupted":
		ev.Kind = canon.EventAborted
	case m.Type == "idle" && m.Error != nil && stepError != nil && *m.Error == *stepError:
		// Idle can repeat a failed step, but a failure before a model is
		// selected is only recorded on the idle message.
		return ev, false
	case m.Error != nil:
		ev.Kind = canon.EventAPIError
		ev.Label = cmp.Or(m.Error.Type, m.Error.Name, "error")
		if ev.Label == "MessageAbortedError" {
			ev.Kind = canon.EventAborted
		}
		ev.Detail = canon.TruncateBytes(cmp.Or(m.Error.Message, m.Error.Data.Message), canon.EventDetailLimit)
	default:
		return ev, false
	}
	return ev, true
}
