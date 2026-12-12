package triage

import (
	"context"
	"net/http"
	"slices"

	"github.com/reusing-code/postfach/backend/internal/accounts"
	"github.com/reusing-code/postfach/backend/internal/httputil"
	"github.com/reusing-code/postfach/backend/internal/middleware"
)

// ruleAccount returns the IMAP mailbox the rules belong to. A disabled
// mailbox keeps its rules editable.
func (s *Service) ruleAccount(ctx context.Context, userID, accountID string) (accounts.Account, error) {
	acc, err := s.Accounts.Get(ctx, userID, accountID)
	if err != nil {
		return accounts.Account{}, err
	}
	if acc.Kind != accounts.KindIMAP || acc.Triage == nil {
		return accounts.Account{}, accounts.ErrNotIMAP
	}
	return acc, nil
}

// checkTargets accepts the keys of usable targets only; with a copy mailbox
// that is gone there are none.
func (s *Service) checkTargets(ctx context.Context, userID string, acc accounts.Account, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	cm, err := s.copyMailboxOf(ctx, userID, acc.ID, *acc.Triage)
	if err != nil {
		return err
	}
	targets := cm.targets
	for _, k := range keys {
		if !slices.ContainsFunc(targets, func(t accounts.Target) bool { return t.Key == k }) {
			return ErrUnknownTarget
		}
	}
	return nil
}

func (s *Service) ListRules(ctx context.Context, userID, accountID string) ([]Rule, error) {
	if _, err := s.ruleAccount(ctx, userID, accountID); err != nil {
		return nil, err
	}
	return s.Rules.List(ctx, userID, accountID)
}

// CreateRule stores a validated rule whose copy keys are configured targets
// of the mailbox.
func (s *Service) CreateRule(ctx context.Context, userID, accountID string, in RuleInput) (Rule, error) {
	acc, err := s.ruleAccount(ctx, userID, accountID)
	if err != nil {
		return Rule{}, err
	}
	if err := s.checkTargets(ctx, userID, acc, in.CopyTo); err != nil {
		return Rule{}, err
	}
	return s.Rules.Create(ctx, userID, accountID, in, s.now())
}

func (s *Service) UpdateRule(ctx context.Context, userID, accountID, ruleID string, in RuleInput) (Rule, error) {
	acc, err := s.ruleAccount(ctx, userID, accountID)
	if err != nil {
		return Rule{}, err
	}
	if err := s.checkTargets(ctx, userID, acc, in.CopyTo); err != nil {
		return Rule{}, err
	}
	return s.Rules.Update(ctx, userID, accountID, ruleID, in, s.now())
}

func (s *Service) DeleteRule(ctx context.Context, userID, accountID, ruleID string) error {
	if _, err := s.ruleAccount(ctx, userID, accountID); err != nil {
		return err
	}
	return s.Rules.Delete(ctx, userID, accountID, ruleID)
}

// ruleIDs reads the account and rule IDs of the path.
func (h *Handler) ruleIDs(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return "", "", false
	}
	ruleID, ok := httputil.PathUUID(h.logger, w, r, "ruleId", "invalid rule id")
	if !ok {
		return "", "", false
	}
	return id.String(), ruleID.String(), true
}

func (h *Handler) readRule(w http.ResponseWriter, r *http.Request) (RuleInput, bool) {
	var in RuleInput
	if err := httputil.ReadJSON(r, &in); err != nil {
		httputil.BodyError(h.logger, w, err, "invalid request body")
		return in, false
	}
	if err := in.Validate(); err != nil {
		httputil.WriteError(h.logger, w, http.StatusBadRequest, "invalid_input", err.Error())
		return in, false
	}
	return in, true
}

// ListRules is GET /accounts/{id}/triage/rules.
func (h *Handler) ListRules(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	rules, err := h.svc.ListRules(r.Context(), middleware.GetUserID(r.Context()), id.String())
	if err != nil {
		h.writeError(w, id.String(), err)
		return
	}
	httputil.WriteJSON(h.logger, w, http.StatusOK, map[string]any{"items": rules})
}

// CreateRule is POST /accounts/{id}/triage/rules.
func (h *Handler) CreateRule(w http.ResponseWriter, r *http.Request) {
	id, ok := httputil.PathUUID(h.logger, w, r, "id", "invalid account id")
	if !ok {
		return
	}
	in, ok := h.readRule(w, r)
	if !ok {
		return
	}
	rule, err := h.svc.CreateRule(r.Context(), middleware.GetUserID(r.Context()), id.String(), in)
	if err != nil {
		h.writeError(w, id.String(), err)
		return
	}
	h.logger.Info("triage rule created", "account_id", id.String(), "rule_id", rule.ID)
	httputil.WriteJSON(h.logger, w, http.StatusCreated, rule)
}

// UpdateRule is PUT /accounts/{id}/triage/rules/{ruleId}.
func (h *Handler) UpdateRule(w http.ResponseWriter, r *http.Request) {
	id, ruleID, ok := h.ruleIDs(w, r)
	if !ok {
		return
	}
	in, ok := h.readRule(w, r)
	if !ok {
		return
	}
	rule, err := h.svc.UpdateRule(r.Context(), middleware.GetUserID(r.Context()), id, ruleID, in)
	if err != nil {
		h.writeError(w, id, err)
		return
	}
	h.logger.Info("triage rule updated", "account_id", id, "rule_id", ruleID)
	httputil.WriteJSON(h.logger, w, http.StatusOK, rule)
}

// DeleteRule is DELETE /accounts/{id}/triage/rules/{ruleId}.
func (h *Handler) DeleteRule(w http.ResponseWriter, r *http.Request) {
	id, ruleID, ok := h.ruleIDs(w, r)
	if !ok {
		return
	}
	if err := h.svc.DeleteRule(r.Context(), middleware.GetUserID(r.Context()), id, ruleID); err != nil {
		h.writeError(w, id, err)
		return
	}
	h.logger.Info("triage rule deleted", "account_id", id, "rule_id", ruleID)
	w.WriteHeader(http.StatusNoContent)
}
