package emailinsight

import (
	"context"

	"github.com/pitabwire/util"
)

// SignalPrompt is the candidate-safe question "did this happen?" derived from
// one suggested email signal. It carries only structured metadata, never a
// mailbox body, sender address, provider token or password.
type SignalPrompt struct {
	CandidateID     string
	SignalID        string
	ApplicationID   string
	SignalKind      string
	Employer        string
	Role            string
	StageSuggestion string
}

// PromptSender is the gated outbound channel for confirm/correct prompts.
// In-app prompts come from the tracker; WhatsApp delivery stays off until
// P1-09 enables it. A nil sender or PromptsEnabled=false sends nothing.
type PromptSender interface {
	SendSignalPrompt(ctx context.Context, prompt SignalPrompt) error
}

// maybeSendPrompt delivers a prompt only when an operator has enabled an
// outbound channel. P1-04 leaves the WhatsApp path off.
func (w *Worker) maybeSendPrompt(ctx context.Context, signal *Signal) {
	if w == nil || !w.PromptsEnabled || w.Prompts == nil || signal == nil {
		return
	}
	prompt := SignalPrompt{
		CandidateID:     signal.CandidateID,
		SignalID:        signal.ID,
		ApplicationID:   signal.ApplicationID,
		SignalKind:      signal.SignalKind,
		Employer:        signal.Employer,
		Role:            signal.Role,
		StageSuggestion: signal.StageSuggestion,
	}
	if err := w.Prompts.SendSignalPrompt(ctx, prompt); err != nil {
		util.Log(ctx).WithError(err).WithField("signal_id", signal.ID).
			Warn("email-insight: send prompt failed")
	}
}
