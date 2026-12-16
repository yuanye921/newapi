package openai

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

type realtimeInputTokens struct{ text, audio int }

func (n realtimeInputTokens) apply(to *dto.RealtimeUsage, sign int) {
	to.InputTokenDetails.TextTokens += sign * n.text
	to.InputTokenDetails.AudioTokens += sign * n.audio
	to.InputTokens += sign * (n.text + n.audio)
	to.TotalTokens += sign * (n.text + n.audio)
}

type realtimeCreate struct {
	id     string
	inline realtimeInputTokens
	input  realtimeInputTokens
}

// Keep inputs sent as conversation items separate from a create's inline
// instructions. Only the latter disappear when the provider rejects a create.
type realtimeRequests struct {
	current             *realtimeCreate
	waiting             []realtimeCreate
	held                realtimeInputTokens
	lastCommandIsCreate bool
}

func (r *realtimeRequests) submitted(id string, text, audio int, queued bool, pending *dto.RealtimeUsage) {
	r.lastCommandIsCreate = true
	request := realtimeCreate{id: id, inline: realtimeInputTokens{text, audio}}
	if !queued {
		r.current = &request
		return
	}
	request.input = realtimeInputTokens{pending.InputTokenDetails.TextTokens, pending.InputTokenDetails.AudioTokens}
	r.held.text += request.input.text
	r.held.audio += request.input.audio
	r.waiting = append(r.waiting, request)
	*pending = dto.RealtimeUsage{}
}

func (r *realtimeRequests) otherClientCommand() {
	r.lastCommandIsCreate = false
}

func (r *realtimeRequests) advance(turn, pending *dto.RealtimeUsage) {
	r.current = nil
	if len(r.waiting) == 0 {
		r.lastCommandIsCreate = false
		tokens := realtimeInputTokens{pending.InputTokenDetails.TextTokens, pending.InputTokenDetails.AudioTokens}
		tokens.apply(turn, 1)
		*pending = dto.RealtimeUsage{}
		return
	}
	next := r.waiting[0]
	r.waiting[0] = realtimeCreate{}
	r.waiting = r.waiting[1:]
	r.current = &next
	next.input.apply(turn, 1)
	r.held.text -= next.input.text
	r.held.audio -= next.input.audio
}

func (r *realtimeRequests) removeWaitingAt(i int, pending *dto.RealtimeUsage) {
	request := r.waiting[i]
	if i == len(r.waiting)-1 {
		// A matched rejection consumes the most recent command too. A later
		// anonymous error cannot be assigned to an older pending response.
		r.lastCommandIsCreate = false
	}
	r.waiting = slices.Delete(r.waiting, i, i+1)
	retained := realtimeInputTokens{request.input.text - request.inline.text, request.input.audio - request.inline.audio}
	if i < len(r.waiting) {
		r.waiting[i].input.text += retained.text
		r.waiting[i].input.audio += retained.audio
		r.held.text -= request.inline.text
		r.held.audio -= request.inline.audio
	} else {
		retained.apply(pending, 1)
		r.held.text -= request.input.text
		r.held.audio -= request.input.audio
	}
}

func (r *realtimeRequests) rejected(frame []byte, started bool, turn, pending *dto.RealtimeUsage) {
	// The outer event_id belongs to the error, not the failed client command.
	var failure struct {
		Error struct {
			Code    string `json:"code"`
			EventID string `json:"event_id"`
			Param   string `json:"param"`
		} `json:"error"`
	}
	if common.Unmarshal(frame, &failure) != nil {
		return
	}
	id := failure.Error.EventID
	if id == "" {
		if !r.lastCommandIsCreate {
			return
		}
		// A provider may use a generic error code and identify the actual
		// operation only by its parameter path.
		param := strings.ToLower(strings.TrimSpace(failure.Error.Param))
		root, _, _ := strings.Cut(param, ".")
		switch root {
		case "session", "input_audio_buffer", "audio", "item", "item_id", "conversation", "response_id":
			return
		}
		code := strings.ToLower(strings.TrimSpace(failure.Error.Code))
		for _, prefix := range []string{
			"input_audio_",
			"item_",
			"conversation_item_",
			"response_cancel_",
			"session_",
		} {
			if strings.HasPrefix(code, prefix) {
				return
			}
		}
		if len(r.waiting) > 0 {
			r.removeWaitingAt(len(r.waiting)-1, pending)
			return
		}
		if !started && r.current != nil {
			r.current.inline.apply(turn, -1)
			r.advance(turn, pending)
		}
		return
	}
	if !started && r.current != nil && r.current.id == id {
		r.current.inline.apply(turn, -1)
		r.advance(turn, pending)
		return
	}
	for i, request := range r.waiting {
		if request.id != id {
			continue
		}
		r.removeWaitingAt(i, pending)
		return
	}
}
