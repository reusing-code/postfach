package backup

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/reusing-code/postfach/backend/internal/accounts"
)

var (
	ErrRunning    = errors.New("a backup of this account is running")
	ErrDisabled   = errors.New("account is disabled")
	ErrNotIMAP    = errors.New("account has no mailbox connection")
	ErrNotStarted = errors.New("backup manager is not started")
)

// Activity states of an account.
const (
	ActivityIdle    = "idle"
	ActivityQueued  = "queued"
	ActivityRunning = "running"
)

type activity struct {
	state string
	runID string
}

// Manager starts runs in the background and knows which account is busy.
// One account never has two runs at once.
type Manager struct {
	engine   *Engine
	accounts *accounts.Store
	runs     *RunStore
	logger   *slog.Logger

	mu     sync.Mutex
	active map[string]activity
	ctx    context.Context
	wg     *sync.WaitGroup

	// afterNewRun, when set by a test, runs after the run row is written.
	afterNewRun func()
	// afterPreCheck, when set by a test, runs between Start's first check
	// and the reservation.
	afterPreCheck func()
}

func NewManager(engine *Engine, accts *accounts.Store, runs *RunStore, logger *slog.Logger) *Manager {
	return &Manager{engine: engine, accounts: accts, runs: runs, logger: logger, active: map[string]activity{}}
}

// Bind gives the manager the server's background context and wait group;
// runs end with ctx (as interrupted) and are counted in wg.
func (m *Manager) Bind(ctx context.Context, wg *sync.WaitGroup) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ctx, m.wg = ctx, wg
}

// Active reports what the account is doing.
func (m *Manager) Active(accountID string) (state, runID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.active[accountID]
	if !ok {
		return ActivityIdle, ""
	}
	return a.state, a.runID
}

// Busy reports whether the account is queued or running.
func (m *Manager) Busy(accountID string) bool {
	state, _ := m.Active(accountID)
	return state != ActivityIdle
}

// Reserve marks the account busy without a run, for an operation that must
// not overlap a backup (deleting the mailbox). ok is false when the account
// is queued or running; otherwise the caller must call release.
func (m *Manager) Reserve(accountID string) (release func(), ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, busy := m.active[accountID]; busy {
		return nil, false
	}
	m.active[accountID] = activity{state: ActivityQueued}
	return func() { m.release(accountID) }, true
}

func (m *Manager) check(ctx context.Context, userID, accountID string) (accounts.Account, error) {
	acc, err := m.accounts.Get(ctx, userID, accountID)
	if err != nil {
		return accounts.Account{}, err
	}
	switch {
	case acc.Kind != accounts.KindIMAP:
		return accounts.Account{}, ErrNotIMAP
	case !acc.Enabled:
		return accounts.Account{}, ErrDisabled
	}
	return acc, nil
}

func (m *Manager) newRun(ctx context.Context, userID, accountID string, t Trigger) (*Run, error) {
	run := &Run{ID: uuid.NewString(), AccountID: accountID, UserID: userID, Trigger: t, State: StateRunning, StartedAt: time.Now().UTC()}
	if err := m.runs.Create(ctx, run); err != nil {
		return nil, err
	}
	return run, nil
}

// Start creates a run for one account and runs it in the background.
func (m *Manager) Start(ctx context.Context, userID, accountID string, t Trigger) (string, error) {
	if _, err := m.check(ctx, userID, accountID); err != nil {
		return "", err
	}
	if m.afterPreCheck != nil {
		m.afterPreCheck()
	}
	m.mu.Lock()
	if m.ctx == nil {
		m.mu.Unlock()
		return "", ErrNotStarted
	}
	if err := m.ctx.Err(); err != nil {
		m.mu.Unlock()
		return "", err
	}
	if _, busy := m.active[accountID]; busy {
		m.mu.Unlock()
		return "", ErrRunning
	}
	// The account is reserved while the run row is written, without holding
	// the lock across the database write.
	m.active[accountID] = activity{state: ActivityQueued}
	bgCtx, wg := m.ctx, m.wg
	m.mu.Unlock()

	// A delete that committed since the first check must answer not_found,
	// not fail on the runs foreign key; one still running holds the
	// reservation and was refused above.
	if _, err := m.check(ctx, userID, accountID); err != nil {
		m.release(accountID)
		return "", err
	}
	run, err := m.newRun(ctx, userID, accountID, t)
	if err != nil {
		m.release(accountID)
		return "", err
	}
	if m.afterNewRun != nil {
		m.afterNewRun()
	}
	// Shutdown may have begun while the row was written; a run started now
	// could outlive the server's wait for its background work.
	m.mu.Lock()
	if err := bgCtx.Err(); err != nil {
		m.mu.Unlock()
		now := time.Now().UTC()
		run.State, run.ErrorCode, run.FinishedAt = StateInterrupted, CodeInterrupted, &now
		if ferr := m.runs.Finish(context.WithoutCancel(ctx), run); ferr != nil {
			m.logger.Error("storing run result failed", "run_id", run.ID, "error", ferr)
		}
		m.release(accountID)
		return "", err
	}
	m.active[accountID] = activity{state: ActivityRunning, runID: run.ID}
	wg.Go(func() {
		defer m.release(accountID)
		m.engine.Run(bgCtx, run)
	})
	m.mu.Unlock()
	return run.ID, nil
}

// StartAll queues every enabled IMAP account of the user that has at least
// one selected folder and is not busy, and backs them up one after the other.
func (m *Manager) StartAll(ctx context.Context, userID string, t Trigger) ([]string, error) {
	list, err := m.accounts.List(ctx, userID)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.ctx == nil {
		return nil, ErrNotStarted
	}
	if m.ctx.Err() != nil {
		return nil, m.ctx.Err()
	}
	queued := []string{}
	skipped := 0
	for _, acc := range list {
		if acc.Kind != accounts.KindIMAP || !acc.Enabled {
			continue
		}
		if len(acc.Folders) == 0 {
			skipped++
			continue
		}
		if _, busy := m.active[acc.ID]; busy {
			continue
		}
		m.active[acc.ID] = activity{state: ActivityQueued}
		queued = append(queued, acc.ID)
	}
	if skipped > 0 {
		m.logger.Debug("mailboxes without folders skipped", "user_id", userID, "count", skipped)
	}
	if len(queued) == 0 {
		return queued, nil
	}
	bgCtx := m.ctx
	m.wg.Go(func() {
		for i, id := range queued {
			if bgCtx.Err() != nil {
				for _, rest := range queued[i:] {
					m.release(rest)
				}
				return
			}
			m.runQueued(bgCtx, userID, id, t)
		}
	})
	return queued, nil
}

func (m *Manager) runQueued(ctx context.Context, userID, accountID string, t Trigger) {
	defer m.release(accountID)
	// The account may have been disabled, deleted or emptied of folders while queued.
	if acc, err := m.check(ctx, userID, accountID); err != nil || len(acc.Folders) == 0 {
		return
	}
	run, err := m.newRun(ctx, userID, accountID, t)
	if err != nil {
		m.logger.Error("creating run failed", "account_id", accountID, "error", err)
		return
	}
	m.mu.Lock()
	m.active[accountID] = activity{state: ActivityRunning, runID: run.ID}
	m.mu.Unlock()
	m.engine.Run(ctx, run)
}

func (m *Manager) release(accountID string) {
	m.mu.Lock()
	delete(m.active, accountID)
	m.mu.Unlock()
}

// UserLister lists the IDs of all users (for the scheduler).
type UserLister func(ctx context.Context) ([]string, error)

// Scheduler starts "back up all" for every user at a fixed interval. StartAll
// skips busy accounts and mailboxes without a selected folder.
type Scheduler struct {
	manager  *Manager
	users    UserLister
	interval time.Duration
	logger   *slog.Logger
}

func NewScheduler(m *Manager, users UserLister, interval time.Duration, logger *slog.Logger) *Scheduler {
	return &Scheduler{manager: m, users: users, interval: interval, logger: logger}
}

// Start runs the scheduler on wg until ctx ends.
func (s *Scheduler) Start(ctx context.Context, wg *sync.WaitGroup) {
	wg.Go(func() {
		ticker := time.NewTicker(s.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.tick(ctx)
			}
		}
	})
}

func (s *Scheduler) tick(ctx context.Context) {
	ids, err := s.users(ctx)
	if err != nil {
		s.logger.Error("listing users for scheduled backups failed", "error", err)
		return
	}
	for _, id := range ids {
		queued, err := s.manager.StartAll(ctx, id, TriggerSchedule)
		if err != nil {
			if ctx.Err() == nil {
				s.logger.Error("starting scheduled backups failed", "user_id", id, "error", err)
			}
			continue
		}
		if len(queued) > 0 {
			s.logger.Info("scheduled backups queued", "user_id", id, "accounts", len(queued))
		}
	}
}
