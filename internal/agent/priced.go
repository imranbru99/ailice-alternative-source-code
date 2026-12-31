package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// Counted is an answer with the tokens on both sides. Known is false when the service did not count them.
type Counted struct {
	Text    string
	In, Out int64
	Known   bool
}

// Ask sends one request without tools and reads how many tokens it took.
func (m Model) Ask(ctx context.Context, msgs []Message) (Counted, error) {
	b, err := json.Marshal(map[string]any{"model": m.Name, "messages": msgs, "max_tokens": m.MaxTokens, "temperature": 0})
	if err != nil {
		return Counted{}, err
	}
	rq, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(m.Base, "/")+"/chat/completions", bytes.NewReader(b))
	if err != nil {
		return Counted{}, err
	}
	rq.Header.Set("Content-Type", "application/json")
	if m.Key != "" {
		rq.Header.Set("Authorization", "Bearer "+m.Key)
	}
	rs, err := ModelClient(m.AllowPrivate, 3*time.Minute).Do(rq)
	if err != nil {
		return Counted{}, unreachable(err)
	}
	defer rs.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(rs.Body, 4<<20))
	if err != nil {
		return Counted{}, unreachable(err)
	}
	if rs.StatusCode != 200 {
		return Counted{}, refused(rs.StatusCode, raw)
	}
	var out struct {
		Choices []struct{ Message Message }
		Usage   struct {
			In  int64 `json:"prompt_tokens"`
			Out int64 `json:"completion_tokens"`
		}
	}
	if json.Unmarshal(raw, &out) != nil || len(out.Choices) == 0 {
		return Counted{}, &Failure{Status: 200, text: "the model returned an unreadable answer"}
	}
	c := Counted{Text: out.Choices[0].Message.Content, In: out.Usage.In, Out: out.Usage.Out}
	c.Known = c.In > 0 && c.Out >= 0
	return c, nil
}

// Private reports whether the request was refused because of a private address. Nothing was sent then.
func (f *Failure) Private() bool {
	return errors.Is(f.cause, errPrivate)
}
