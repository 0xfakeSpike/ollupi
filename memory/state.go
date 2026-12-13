package memory

import "time"

type Cursor struct {
	Seq    int64  `json:"seq"`
	Thread string `json:"thread,omitempty"`
	Turn   string `json:"turn,omitempty"`
}

type FailureCode string

const (
	ModelRequest    FailureCode = "model_request"
	InvalidResponse FailureCode = "invalid_response"
	BadEvidence     FailureCode = "evidence"
	Storage         FailureCode = "storage"
)

var FailureCodes = []FailureCode{ModelRequest, InvalidResponse, BadEvidence, Storage}

type Failure struct {
	Code  FailureCode `json:"code"`
	Error string      `json:"error"`
}

type Skip struct {
	At     time.Time `json:"at"`
	Thread string    `json:"threadId"`
	Turn   string    `json:"turnId"`
	Failure
}

// A job contains references only. Re-read the source and forgotten records
// on every attempt, even after interruption or restart.
type Job struct {
	Review   []string  `json:"review,omitempty"`
	Turn     Cursor    `json:"turn"`
	Audit    bool      `json:"audit,omitempty"`
	AfterSeq int64     `json:"afterSeq,omitempty"`
	Attempts int       `json:"attempts,omitempty"`
	RetryAt  time.Time `json:"retryAt,omitzero"`
	Failure  *Failure  `json:"failure,omitempty"`
}

type State struct {
	ReviewRequested bool      `json:"reviewRequested,omitempty"`
	ReviewSince     time.Time `json:"reviewSince,omitzero"`
	ReviewRetired   int       `json:"reviewRetired,omitempty"`

	// Cursor covers enqueued turns. Jobs and cursor are committed atomically.
	Initialized bool       `json:"initialized,omitempty"`
	Jobs        []Job      `json:"jobs,omitempty"`
	Cursor      Cursor     `json:"-"`
	Attempts    int        `json:"attempts,omitempty"`
	NextAttempt *time.Time `json:"nextAttempt,omitempty"`
	Skipped     int64      `json:"skipped"`
	LastSuccess *time.Time `json:"lastSuccess,omitempty"`
	LastFailure *Failure   `json:"lastFailure,omitempty"`
	LastSkip    *Skip      `json:"lastSkip,omitempty"`
}

func (s State) PendingReviews() int {
	n := 0
	for _, j := range s.Jobs {
		if len(j.Review) > 0 {
			n++
		}
	}
	if s.ReviewRequested {
		n++
	}
	return n
}

const MaxAttempts = 10

func (s *State) Fail(job Job, f Failure, now time.Time) {
	f.Error = clip(f.Error, maxReasonRunes)
	if job.Attempts+1 >= MaxAttempts {
		s.Skipped++
		s.LastSkip = &Skip{At: now, Thread: job.Turn.Thread, Turn: job.Turn.Turn, Failure: f}
		return
	}
	job.RetryAt = now.Add(time.Duration(min(60, 1<<min(job.Attempts, 6))) * time.Minute)
	job.Attempts++
	job.Failure = &f
	s.Jobs = append(s.Jobs, job)
}

// Next also projects the earliest retry into the public status.
func (s *State) Next(now time.Time) int {
	s.Attempts, s.NextAttempt, s.LastFailure = 0, nil, nil
	ready := -1
	for i, j := range s.Jobs {
		if !j.RetryAt.After(now) && (ready < 0 || len(s.Jobs[ready].Review) > 0 && len(j.Review) == 0) {
			ready = i
		}
		if j.Failure != nil && (s.NextAttempt == nil || j.RetryAt.Before(*s.NextAttempt)) {
			s.Attempts, s.NextAttempt, s.LastFailure = j.Attempts, &j.RetryAt, j.Failure
		}
	}
	return ready
}
