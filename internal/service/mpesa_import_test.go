package service

import (
	"testing"
	"time"

	"budgetapp/internal/mpesa"
)

func TestStatementOpening(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	bal := func(v float64) *float64 { return &v }
	messages := []mpesa.Message{
		// Same second: Fuliza draw then payment with a folded fee; skipped as anchor.
		{Code: "AAA", Kind: mpesa.KindFulizaDraw, Amount: 50, OccurredAt: t0, Balance: bal(60)},
		{Code: "AAA", Kind: mpesa.KindSent, Amount: 50, Fee: 7, OccurredAt: t0, Balance: bal(3)},
		// First clean anchor: 3 + 500 received = 503.
		{Code: "BBB", Kind: mpesa.KindReceived, Amount: 500, OccurredAt: t0.Add(time.Minute), Balance: bal(503)},
	}
	// Before: 10; +50 draw, -57 payment, +500 received -> 503.
	got, ok := statementOpening(messages)
	if !ok || got != 10 {
		t.Fatalf("opening = %v, %v; want 10", got, ok)
	}

	reversalFirst := []mpesa.Message{{Code: "CCC", Kind: mpesa.KindReversal, OccurredAt: t0}}
	if _, ok := statementOpening(reversalFirst); ok {
		t.Fatal("a reversal before the anchor must not produce an opening balance")
	}
}
