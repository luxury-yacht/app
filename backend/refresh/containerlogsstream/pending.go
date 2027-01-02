package containerlogsstream

import (
	"context"
	"slices"
	"sync"

	"github.com/luxury-yacht/app/backend/internal/containerlogs"
)

// entryAdder receives entries from followers. It never blocks: a follower must
// keep reading its stream even when the client is slow.
type entryAdder interface {
	add(Entry)
}

// pendingEntries holds every follower's entries until the session sends them.
//
// Until the first snapshot it collects history: it keeps only the newest
// entries the client's buffer can hold, whatever order the containers' history
// arrives in, and counts the rest as trimmed. After that it is bounded; once
// full, new entries are dropped and counted so the client can be told the view
// fell behind.
type pendingEntries struct {
	mu           sync.Mutex
	entries      []Entry
	bytes        int
	dropped      int
	limitEntries int
	limitBytes   int
	notify       chan struct{}
	history      *containerlogs.NewestWindow[Entry]
}

func newPendingEntries(limitEntries, limitBytes int) *pendingEntries {
	return &pendingEntries{limitEntries: limitEntries, limitBytes: limitBytes, notify: make(chan struct{}, 1)}
}

// collectHistory makes the buffer collect history within the client's buffer
// limits until takeSnapshot.
func (p *pendingEntries) collectHistory(maxEntries, maxBytes int) *pendingEntries {
	p.history = containerlogs.NewNewestWindow(maxEntries, maxBytes, entryTimestamp, entryLineBytes)
	return p
}

func entryLineBytes(entry Entry) int { return len(entry.Line) }

func (p *pendingEntries) add(entry Entry) {
	size := len(entry.Line)
	p.mu.Lock()
	if p.history != nil {
		p.history.Add(entry)
	} else if len(p.entries) >= p.limitEntries || p.bytes+size > p.limitBytes {
		p.dropped++
	} else {
		p.entries = append(p.entries, entry)
		p.bytes += size
	}
	p.mu.Unlock()
	select {
	case p.notify <- struct{}{}:
	default:
	}
}

// One log stream covers a single namespace.
type logTarget struct {
	pod, container  string
	init, ephemeral bool
}

func targetOf(entry Entry) logTarget {
	return logTarget{entry.Pod, entry.Container, entry.IsInit, entry.IsEphemeral}
}

type entryBatch struct {
	entries          []Entry
	trimmed, dropped int
	issues           []containerlogs.TargetIssue
	denied           map[logTarget]bool
}

// The timer and the issue notification can arrive in either order. Capture
// both together so no buffered line follows its own access denial and a
// recovered stream's first line follows the clearance of its issue.
func (p *pendingEntries) take(issues *issueSet) entryBatch {
	p.mu.Lock()
	batch := entryBatch{entries: p.entries, dropped: p.dropped, issues: issues.take()}
	history := p.history
	p.entries, p.bytes, p.dropped, p.history = nil, 0, 0, nil
	p.mu.Unlock()
	if history != nil {
		batch.entries, batch.trimmed = history.Take()
	}
	for _, issue := range batch.issues {
		if issue.State == containerlogs.IssueForbidden {
			if batch.denied == nil {
				batch.denied = make(map[logTarget]bool)
			}
			batch.denied[logTarget{issue.Pod, issue.Container, issue.IsInit, issue.IsEphemeral}] = true
		}
	}
	if len(batch.denied) > 0 {
		batch.entries = slices.DeleteFunc(batch.entries, func(entry Entry) bool { return batch.denied[targetOf(entry)] })
	}
	return batch
}

// size returns the number of held entries and their line bytes.
func (p *pendingEntries) size() (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries), p.bytes
}

// snapshotWait tracks the followers started for a session's first snapshot.
// It closes done once every one of them has delivered its history, and ignores
// followers started after the initial set is sealed.
type snapshotWait struct {
	mu       sync.Mutex
	expected map[string]struct{}
	sealed   bool
	done     chan struct{}
}

func newSnapshotWait() *snapshotWait {
	return &snapshotWait{expected: map[string]struct{}{}, done: make(chan struct{})}
}

// expect registers an initial follower and returns its caught-up callback.
func (w *snapshotWait) expect(key string) func() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.sealed {
		return func() {
			// Registration is over: the snapshot does not wait for this follower.
		}
	}
	w.expected[key] = struct{}{}
	var once sync.Once
	return func() { once.Do(func() { w.caughtUp(key) }) }
}

// seal ends registration; the snapshot can complete once the registered
// followers catch up.
func (w *snapshotWait) seal() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sealed = true
	w.closeIfCompleteLocked()
}

func (w *snapshotWait) caughtUp(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.expected, key)
	w.closeIfCompleteLocked()
}

func (w *snapshotWait) closeIfCompleteLocked() {
	if !w.sealed || len(w.expected) > 0 {
		return
	}
	select {
	case <-w.done:
	default:
		close(w.done)
	}
}

// issueSet holds the current problem, if any, for each container target. It
// signals notify whenever the list changes. A nil set ignores updates.
type issueSet struct {
	mu     sync.Mutex
	issues map[string]targetProblem
	notify chan struct{}
}

type targetProblem struct {
	issue containerlogs.TargetIssue
	// On the first denial, only this target's recovered stream must wait
	// until delivery takes the batch holding the old history.
	unreported chan struct{}
	retired    bool
}

func newIssueSet() *issueSet {
	return &issueSet{issues: map[string]targetProblem{}, notify: make(chan struct{}, 1)}
}

func (s *issueSet) set(key string, issue containerlogs.TargetIssue) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	problem := s.issues[key]
	// A transient failure does not grant access. Only a successful open
	// can clear the denial while the target is still being followed.
	if problem.issue.State == containerlogs.IssueForbidden {
		problem.retired = false
		s.issues[key] = problem
		return
	}
	if problem.issue == issue {
		return
	}
	if issue.State == containerlogs.IssueForbidden {
		problem.unreported = make(chan struct{})
	}
	problem.issue = issue
	s.issues[key] = problem
	s.signal()
}

// take runs under the pending buffer lock, so no recovered line can land
// among the entries being discarded. Cancellation never waits for delivery.
func (s *issueSet) granted(ctx context.Context, key string) bool {
	if s == nil {
		return true
	}
	s.mu.Lock()
	reported := s.issues[key].unreported
	s.mu.Unlock()
	if reported != nil {
		select {
		case <-ctx.Done():
			return false
		case <-reported:
		}
	}
	s.clear(key)
	return true
}

func (s *issueSet) clear(key string) {
	s.retain(func(candidate string) bool { return candidate != key })
}

func (s *issueSet) retain(keep func(key string) bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, problem := range s.issues {
		if keep(key) {
			continue
		}
		if problem.unreported != nil {
			problem.retired = true
			s.issues[key] = problem
			continue
		}
		delete(s.issues, key)
		s.signal()
	}
}

// take transfers the current issues to the batch in target order.
func (s *issueSet) take() []containerlogs.TargetIssue {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.issues))
	for key := range s.issues {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	issues := make([]containerlogs.TargetIssue, 0, len(keys))
	for _, key := range keys {
		problem := s.issues[key]
		issues = append(issues, problem.issue)
		if problem.unreported == nil {
			continue
		}
		close(problem.unreported)
		problem.unreported = nil
		if problem.retired {
			delete(s.issues, key)
			s.signal()
		} else {
			s.issues[key] = problem
		}
	}
	return issues
}

func (s *issueSet) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// warningUpdates holds the newest selection warnings for the delivery loop and
// signals notify when they change. A newer list replaces one the loop has not
// taken yet, so a loop that falls behind still sends the latest. A nil value
// ignores updates.
type warningUpdates struct {
	mu     sync.Mutex
	latest []containerlogs.Warning
	notify chan struct{}
}

func newWarningUpdates() *warningUpdates {
	return &warningUpdates{notify: make(chan struct{}, 1)}
}

func (u *warningUpdates) set(warnings []containerlogs.Warning) {
	if u == nil {
		return
	}
	u.mu.Lock()
	u.latest = append([]containerlogs.Warning(nil), warnings...)
	u.mu.Unlock()
	select {
	case u.notify <- struct{}{}:
	default:
	}
}

// take returns the newest warnings.
func (u *warningUpdates) take() []containerlogs.Warning {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.latest
}
