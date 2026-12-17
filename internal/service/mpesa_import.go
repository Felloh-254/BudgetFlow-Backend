package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"budgetapp/internal/apperr"
	"budgetapp/internal/models"
	"budgetapp/internal/mpesa"
	"budgetapp/internal/repository"
)

const (
	// A running job without a heartbeat for this long is picked up again
	// (server restart or crash). The heartbeat runs every importHeartbeat.
	importStaleAfter = 2 * time.Minute
	importHeartbeat  = 30 * time.Second
	// Rules are preloaded per job and refreshed in case the user saves new
	// ones from the review inbox while a long import is running.
	importRuleRefresh  = 2 * time.Minute
	importJobRetention = 30 * 24 * time.Hour
	importListLimit    = 10
)

// SetImports enables background PDF statement imports.
func (s *MpesaService) SetImports(r *repository.MpesaImportRepository) { s.imports = r }

// ImportStatement decrypts and parses a Safaricom statement in the request
// (so a wrong PIN or unreadable file fails immediately), then queues the
// parsed rows for the background worker. The PDF and its PIN are never
// stored; the parsed rows are dropped once the job finishes.
func (s *MpesaService) ImportStatement(
	ctx context.Context,
	userID, accountID int,
	pdfData []byte,
	password string,
) (*models.MpesaImportJob, error) {
	if s.imports == nil {
		return nil, errors.New("statement imports are not configured")
	}
	var statement *mpesa.StatementImport
	var err error
	if bytes.HasPrefix(bytes.TrimSpace(pdfData[:min(len(pdfData), 1024)]), []byte("%PDF")) {
		statement, err = mpesa.ParseStatement(pdfData, password)
	} else {
		statement, err = mpesa.ParseStatementCSV(pdfData)
	}
	switch {
	case errors.Is(err, mpesa.ErrInvalidPDFPassword):
		return nil, apperr.Validation("the PDF PIN is incorrect")
	case errors.Is(err, mpesa.ErrInvalidStatement):
		s.log.WarnContext(ctx, "mpesa statement rejected", "user_id", userID, "reason", err.Error())
		reason := strings.TrimPrefix(err.Error(), mpesa.ErrInvalidStatement.Error()+": ")
		return nil, apperr.Validation("could not read this M-Pesa statement (" + reason + "); check that it is the full statement from Safaricom, as PDF or CSV")
	case err != nil:
		return nil, fmt.Errorf("parse M-Pesa statement: %w", err)
	}

	account, err := s.resolveMpesaAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}

	items := make([]parsedItem, len(statement.Messages))
	for i := range statement.Messages {
		message := &statement.Messages[i]
		items[i] = parsedItem{index: i, msg: message, sortKey: message.OccurredAt}
	}
	orderParsedItems(items)
	ordered := make([]mpesa.Message, len(items))
	for i, item := range items {
		ordered[i] = *item.msg
	}

	job, err := s.imports.Create(ctx, userID, account.ID, statement.SkippedRows, ordered, len(ordered))
	if err != nil {
		return nil, err
	}
	s.log.InfoContext(ctx, "mpesa statement queued",
		"user_id", userID, "job_id", job.ID,
		"transactions", len(ordered), "skipped_rows", statement.SkippedRows,
	)
	s.nudgeImports()
	return job, nil
}

func (s *MpesaService) GetImport(ctx context.Context, userID, id int) (*models.MpesaImportJob, error) {
	job, err := s.imports.Get(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if job == nil {
		return nil, apperr.ErrNotFound
	}
	return job, nil
}

// ListImports returns the user's recent imports, newest first.
func (s *MpesaService) ListImports(ctx context.Context, userID int) ([]models.MpesaImportJob, error) {
	return s.imports.List(ctx, userID, importListLimit)
}

func (s *MpesaService) nudgeImports() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// RunImportWorker processes queued statement imports one at a time until ctx
// is cancelled. A job interrupted by shutdown resumes from its last saved
// row; rows are idempotent, so repeating one is harmless.
func (s *MpesaService) RunImportWorker(ctx context.Context) {
	if s.imports == nil {
		return
	}
	if n, err := s.imports.DeleteFinishedBefore(ctx, time.Now().Add(-importJobRetention)); err != nil {
		s.log.WarnContext(ctx, "delete old mpesa imports failed", "error", err)
	} else if n > 0 {
		s.log.InfoContext(ctx, "deleted old mpesa imports", "count", n)
	}

	// The ticker also picks up jobs left running by a previous process.
	ticker := time.NewTicker(importStaleAfter / 2)
	defer ticker.Stop()
	for {
		for ctx.Err() == nil {
			claimed, err := s.imports.Claim(ctx, importStaleAfter)
			if err != nil {
				if ctx.Err() == nil {
					s.log.ErrorContext(ctx, "claim mpesa import failed", "error", err)
				}
				break
			}
			if claimed == nil {
				break
			}
			s.runImport(ctx, claimed)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-ticker.C:
		}
	}
}

func (s *MpesaService) runImport(ctx context.Context, c *repository.ClaimedImport) {
	job := &c.Job
	userID := c.UserID
	log := s.log.With("job_id", job.ID, "user_id", userID)

	heartbeatCtx, stopHeartbeat := context.WithCancel(ctx)
	defer stopHeartbeat()
	go s.importHeartbeat(heartbeatCtx, job)

	var messages []mpesa.Message
	if err := json.Unmarshal(c.Messages, &messages); err != nil || len(messages) != job.Total {
		s.failImport(ctx, job, "the saved statement rows could not be read; upload the statement again")
		log.ErrorContext(ctx, "mpesa import payload unreadable", "error", err, "rows", len(messages), "total", job.Total)
		return
	}

	// Transient database errors below leave the job "running"; it is picked
	// up again once its heartbeat goes stale.
	settings, err := s.repo.GetSettings(ctx, userID)
	if err != nil {
		log.ErrorContext(ctx, "mpesa import: load settings failed", "error", err)
		return
	}
	prefs, err := s.loadPrefs(ctx, userID)
	if err != nil {
		log.ErrorContext(ctx, "mpesa import: load rules failed", "error", err)
		return
	}
	rulesAt := time.Now()

	if job.Processed == 0 {
		s.setStatementOpening(ctx, log, job.AccountID, messages)
	}

	log.InfoContext(ctx, "mpesa import started", "from_row", job.Processed, "total", job.Total)
	started := time.Now()
	for i := job.Processed; i < len(messages); i++ {
		if ctx.Err() != nil {
			return
		}
		if time.Since(rulesAt) > importRuleRefresh {
			if fresh, err := s.loadPrefs(ctx, userID); err == nil {
				prefs, rulesAt = fresh, time.Now()
			}
		}
		// A statement is history the user chose to import: post it directly
		// instead of honouring "review every transaction" (meant for live SMS).
		// Rules that ask for review still apply.
		result := s.processWithRules(ctx, userID, job.AccountID, &messages[i], false, nil, prefs)
		if ctx.Err() != nil {
			return // the row may have failed because of shutdown; redo it on resume
		}
		job.Count(result.Status)
		job.Processed = i + 1
		if err := s.imports.SaveProgress(ctx, job); err != nil && ctx.Err() == nil {
			log.WarnContext(ctx, "mpesa import: save progress failed", "error", err)
		}
	}

	// Rows are oldest first, so the last one carrying a balance is current.
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.Balance != nil && m.Kind != mpesa.KindFulizaDraw {
			if err := s.accounts.SetReportedBalance(ctx, job.AccountID, *m.Balance, m.OccurredAt, m.Code); err != nil {
				log.WarnContext(ctx, "save reported balance failed", "error", err)
			}
			break
		}
	}

	job.Retried = s.settleInbox(ctx, userID, settings.ReviewAll)
	s.anchor(ctx, job.AccountID)
	job.Drift = s.drift(ctx, userID, job.AccountID)
	if ctx.Err() != nil {
		return
	}
	job.Status = models.ImportDone
	if err := s.imports.Finish(ctx, job); err != nil {
		log.ErrorContext(ctx, "mpesa import: finish failed", "error", err)
		return
	}
	log.InfoContext(ctx, "mpesa import finished",
		"total", job.Total, "posted", job.Posted, "duplicate", job.Duplicate,
		"review", job.Review, "waiting", job.Waiting, "ignored", job.Ignored,
		"failed", job.Failed, "retried", job.Retried,
		"duration", time.Since(started).Round(time.Second).String(),
	)
}

// importHeartbeat keeps a long job (including the final retry pass, which
// saves no progress) from looking abandoned.
func (s *MpesaService) importHeartbeat(ctx context.Context, job *models.MpesaImportJob) {
	ticker := time.NewTicker(importHeartbeat)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.imports.Touch(ctx, job.ID); err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "mpesa import heartbeat failed", "job_id", job.ID, "error", err)
			}
		}
	}
}

func (s *MpesaService) failImport(ctx context.Context, job *models.MpesaImportJob, reason string) {
	job.Status, job.Error = models.ImportFailed, reason
	if err := s.imports.Finish(ctx, job); err != nil {
		s.log.ErrorContext(ctx, "mpesa import: mark failed", "job_id", job.ID, "error", err)
	}
}

// setStatementOpening starts an M-Pesa account that has no transactions yet
// at the balance it had before the statement's first row, so the imported
// rows end at the real balance instead of starting from zero.
func (s *MpesaService) setStatementOpening(ctx context.Context, log *slog.Logger, accountID int, messages []mpesa.Message) {
	opening, ok := statementOpening(messages)
	if !ok {
		log.InfoContext(ctx, "mpesa import: no reliable row to derive the opening balance from")
		return
	}
	set, err := s.accounts.SetOpeningBalance(ctx, accountID, opening)
	if err != nil {
		log.WarnContext(ctx, "mpesa import: set opening balance failed", "error", err)
		return
	}
	if set {
		log.InfoContext(ctx, "mpesa import: opening balance set from statement", "account_id", accountID)
	}
}

// statementOpening derives the balance before the first row (messages are
// oldest first). Statement rows sharing a second (a payment, its Fuliza
// draw and its fee) have no reliable order between them, so it anchors on
// the first row that is alone at its time, has its own receipt number and
// had no fee folded into it, and only when no reversal comes before it.
func statementOpening(messages []mpesa.Message) (float64, bool) {
	codes := map[string]int{}
	times := map[time.Time]int{}
	for i := range messages {
		codes[messages[i].Code]++
		times[messages[i].OccurredAt]++
	}
	effects := 0.0
	for i := range messages {
		m := &messages[i]
		if m.Kind == mpesa.KindReversal {
			return 0, false
		}
		effects += mpesaEffect(m)
		if m.Balance != nil && m.Fee == 0 && codes[m.Code] == 1 && times[m.OccurredAt] == 1 {
			return round2(*m.Balance - effects), true
		}
	}
	return 0, false
}

func (s *MpesaService) loadRules(ctx context.Context, userID int) (map[[2]string]*models.MpesaRule, error) {
	list, err := s.repo.ListRules(ctx, userID)
	if err != nil {
		return nil, err
	}
	rules := make(map[[2]string]*models.MpesaRule, len(list))
	for i := range list {
		rules[[2]string{list[i].MatchKind, list[i].MatchValue}] = &list[i]
	}
	return rules, nil
}
