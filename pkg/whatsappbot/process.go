package whatsappbot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
)

// Limits per sender.
const (
	DefaultSessionTTL  = 30 * time.Minute
	DefaultWindow      = 10 * time.Minute
	DefaultWindowLimit = 20
	DefaultDailyLimit  = 150
	inboundRetention   = 7 * 24 * time.Hour
	// MaxTextLen is how much of a message the assistant reads.
	MaxTextLen = 1000
)

// Processor runs one inbound message: once (idempotent on its id), with
// the sender's session claimed for the whole step by an optimistic guard,
// so two messages from one sender never interleave, across replicas.
type Processor struct {
	DB          func(ctx context.Context, readOnly bool) *gorm.DB
	Engine      *Engine
	Replies     ReplySender
	SessionTTL  time.Duration
	Window      time.Duration
	WindowLimit int
	DailyLimit  int
	// Now is the clock (tests).
	Now func() time.Time
}

func (p *Processor) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

func orDur(v, d time.Duration) time.Duration {
	if v > 0 {
		return v
	}
	return d
}

func orInt(v, d int) int {
	if v > 0 {
		return v
	}
	return d
}

// Outcome of one message, for metrics and tests.
type Outcome string

// Outcomes.
const (
	OutcomeAnswered  Outcome = "answered"
	OutcomeDuplicate Outcome = "duplicate"
	OutcomeThrottled Outcome = "throttled"
	OutcomeDropped   Outcome = "dropped"
)

// Process handles in from s. The replies are sent inside the transaction:
// if sending fails the step rolls back and the queue redelivers it; if
// the commit fails after sending, the rerun sends the same reply ids,
// which service-notification stores once.
func (p *Processor) Process(ctx context.Context, s Sender, in Input) (Outcome, error) {
	if s.ContactID == "" || in.MessageID == "" {
		return OutcomeDropped, errors.New("whatsappbot: message without sender or id")
	}
	if r := []rune(in.Text); len(r) > MaxTextLen {
		in.Text = string(r[:MaxTextLen])
	}
	now := p.now()
	outcome := OutcomeAnswered
	err := p.DB(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`INSERT INTO whatsapp_inbound_messages (message_id, created_at) VALUES (?, ?) ON CONFLICT DO NOTHING`,
			in.MessageID, now)
		if res.Error != nil {
			return fmt.Errorf("whatsappbot: mark message: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			outcome = OutcomeDuplicate
			return nil
		}
		if err := tx.Exec(`INSERT INTO whatsapp_sessions (contact_id, state, expires_at, window_start, day_start, created_at, modified_at)
			VALUES (?, '{}', ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, s.ContactID, now, now, now, now, now).Error; err != nil {
			return fmt.Errorf("whatsappbot: open session: %w", err)
		}
		if err := dataguard.Claim(tx, "whatsapp_session:"+s.ContactID); err != nil {
			return fmt.Errorf("whatsappbot: claim session: %w", err)
		}
		var rec SessionRecord
		if err := tx.Where("contact_id = ?", s.ContactID).Take(&rec).Error; err != nil {
			return fmt.Errorf("whatsappbot: read session: %w", err)
		}

		var st State
		if len(rec.State) > 0 {
			if err := json.Unmarshal(rec.State, &st); err != nil {
				st = State{}
			}
		}
		if now.After(rec.ExpiresAt) {
			st = State{Lang: st.Lang} // idle: start again at the menu
		}

		over, first := p.count(&rec, now)
		var replies []Reply
		switch {
		case over && first:
			outcome = OutcomeThrottled
			replies = []Reply{{Text: textFor(orLang(st.Lang)).slowDown}}
		case over:
			outcome = OutcomeThrottled
		default:
			replies = p.Engine.Handle(ctx, &st, s, in)
		}

		if len(replies) > 0 {
			if err := p.Replies.Send(ctx, s, in.MessageID, orLang(st.Lang), replies); err != nil {
				return err
			}
		}
		raw, err := json.Marshal(st)
		if err != nil {
			return fmt.Errorf("whatsappbot: encode session: %w", err)
		}
		rec.State = raw
		rec.ExpiresAt = now.Add(orDur(p.SessionTTL, DefaultSessionTTL))
		rec.ModifiedAt = now
		if err := tx.Model(&SessionRecord{}).Where("contact_id = ?", s.ContactID).Updates(map[string]any{
			"state": rec.State, "expires_at": rec.ExpiresAt, "window_start": rec.WindowStart, "window_count": rec.WindowCount,
			"day_start": rec.DayStart, "day_count": rec.DayCount, "throttled": rec.Throttled, "modified_at": now,
		}).Error; err != nil {
			return fmt.Errorf("whatsappbot: save session: %w", err)
		}
		return nil
	})
	if err != nil {
		return OutcomeDropped, err
	}
	util.Log(ctx).WithFields(map[string]any{"contact_id": s.ContactID, "message_id": in.MessageID, "outcome": string(outcome)}).
		Debug("whatsappbot: message handled")
	return outcome, nil
}

func orLang(l string) string {
	if l == "" {
		return LangEN
	}
	return l
}

// count adds the message to the sender's windows: over is true past a
// limit, first the first time in this window (the one "slow down").
func (p *Processor) count(rec *SessionRecord, now time.Time) (over, first bool) {
	window := orDur(p.Window, DefaultWindow)
	if now.Sub(rec.WindowStart) >= window || now.Before(rec.WindowStart) {
		rec.WindowStart, rec.WindowCount, rec.Throttled = now, 0, false
	}
	if y1, m1, d1 := rec.DayStart.UTC().Date(); func() bool { y2, m2, d2 := now.UTC().Date(); return y1 != y2 || m1 != m2 || d1 != d2 }() {
		rec.DayStart, rec.DayCount = now, 0
	}
	rec.WindowCount++
	rec.DayCount++
	if rec.WindowCount > orInt(p.WindowLimit, DefaultWindowLimit) || rec.DayCount > orInt(p.DailyLimit, DefaultDailyLimit) {
		first = !rec.Throttled
		rec.Throttled = true
		return true, first
	}
	return false, false
}

// Purge drops handled-message marks older than a week and sessions idle
// for a day.
func (p *Processor) Purge(ctx context.Context) error {
	db := p.DB(ctx, false).WithContext(ctx)
	now := p.now()
	if err := db.Exec(`DELETE FROM whatsapp_inbound_messages WHERE created_at < ?`, now.Add(-inboundRetention)).Error; err != nil {
		return fmt.Errorf("whatsappbot: purge messages: %w", err)
	}
	if err := db.Exec(`DELETE FROM whatsapp_sessions WHERE expires_at < ?`, now.Add(-24*time.Hour)).Error; err != nil {
		return fmt.Errorf("whatsappbot: purge sessions: %w", err)
	}
	return nil
}
