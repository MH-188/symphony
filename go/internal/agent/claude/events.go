package claude

import (
	"encoding/json"
	"time"
)

// Stream-json wire types for the Claude Code CLI (`--output-format stream-json`).
// Each line of stdout is one JSON object. Fields are extracted leniently
// (SPEC sections 10.3, 13.5): unknown event types and missing fields are
// tolerated rather than failing the session.

// usage mirrors the token-count fields present on result events (top level) and
// assistant events (under message.usage). Counts are per-turn for result events.
type usage struct {
	InputTokens              int `json:"input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
}

func (u usage) input() int {
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}
func (u usage) total() int { return u.input() + u.OutputTokens }

// rawEvent is the common envelope decoded from each stdout line.
type rawEvent struct {
	Type          string          `json:"type"`
	Subtype       string          `json:"subtype"`
	SessionID     string          `json:"session_id"`
	IsError       bool            `json:"is_error"`
	Result        string          `json:"result"`
	UUID          string          `json:"uuid"`
	Usage         *usage          `json:"usage"`
	Message       json.RawMessage `json:"message"`
	RateLimitInfo json.RawMessage `json:"rate_limit_info"`
}

// assistantMessage is the nested message object on assistant events.
type assistantMessage struct {
	ID      string `json:"id"`
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
	Usage *usage `json:"usage"`
}

// event is the parsed, normalized form used by the client.
type event struct {
	typ       string
	subtype   string
	sessionID string
	isError   bool
	turnID    string // result/assistant uuid or message id
	text      string // assistant text or result text
	usage     *usage
	rateLimit json.RawMessage
	raw       []byte
}

// parseEvent decodes one stdout line. A decode failure yields a "malformed"
// event carrying the raw bytes rather than an error, so the read loop never
// aborts on a stray line (SPEC section 10.4).
func parseEvent(line []byte) event {
	var re rawEvent
	if err := json.Unmarshal(line, &re); err != nil {
		return event{typ: "malformed", raw: append([]byte(nil), line...)}
	}

	ev := event{
		typ:       re.Type,
		subtype:   re.Subtype,
		sessionID: re.SessionID,
		isError:   re.IsError,
		turnID:    re.UUID,
		usage:     re.Usage,
		rateLimit: re.RateLimitInfo,
	}

	switch re.Type {
	case "result":
		ev.text = re.Result
	case "assistant":
		var am assistantMessage
		if err := json.Unmarshal(re.Message, &am); err == nil {
			ev.text = assistantText(am)
			if ev.usage == nil {
				ev.usage = am.Usage
			}
			if ev.turnID == "" {
				ev.turnID = am.ID
			}
		}
	}
	return ev
}

func assistantText(am assistantMessage) string {
	for _, c := range am.Content {
		if c.Type == "text" && c.Text != "" {
			return c.Text
		}
	}
	return ""
}

// Event kinds emitted upstream to the orchestrator (SPEC section 10.4).
const (
	KindSessionStarted = "session_started"
	KindTurnCompleted  = "turn_completed"
	KindTurnFailed     = "turn_failed"
	KindNotification   = "notification"
	KindRateLimit      = "rate_limit"
	KindOther          = "other_message"
	KindMalformed      = "malformed"
)

// Usage is the token-count summary surfaced to the orchestrator.
type Usage struct {
	Input  int
	Output int
	Total  int
}

// Event is a structured runtime event emitted to the orchestrator callback.
type Event struct {
	Kind      string
	Timestamp time.Time
	ThreadID  string
	TurnID    string
	SessionID string // "<thread_id>-<turn_id>" when both are known
	Message   string
	Usage     *Usage
	RateLimit json.RawMessage
}

// userMessage is one stream-json input line sent on stdin.
type userMessage struct {
	Type    string `json:"type"`
	Message struct {
		Role    string         `json:"role"`
		Content []contentBlock `json:"content"`
	} `json:"message"`
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func encodeUserMessage(prompt string) ([]byte, error) {
	var m userMessage
	m.Type = "user"
	m.Message.Role = "user"
	m.Message.Content = []contentBlock{{Type: "text", Text: prompt}}
	return json.Marshal(m)
}
