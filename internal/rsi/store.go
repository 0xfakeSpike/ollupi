package rsi

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/0xfakeSpike/ollupi/pkg/sqlitedb"
	"gorm.io/gorm"
)

//go:embed migrations/*.sql
var migrations embed.FS

// ErrNotFound is a turn with no outcome yet.
var ErrNotFound = errors.New("rsi: not found")

// Store is the RSI database, kept apart from the runtime's store.
type Store struct {
	g *gorm.DB
}

func Open(path string) (*Store, error) {
	g, err := sqlitedb.Open(path)
	if err != nil {
		return nil, err
	}
	if err := sqlitedb.Migrate(g, migrations, "migrations"); err != nil {
		sqlitedb.Close(g)
		return nil, fmt.Errorf("rsi: %s: %w", path, err)
	}
	return &Store{g: g}, nil
}

func (s *Store) Close() error { return sqlitedb.Close(s.g) }

type outcomeRow struct {
	TurnID     string
	ThreadID   string
	UserID     string
	Label      string
	Confidence float64
	Layer      string
	Evidence   string
	LabeledAt  time.Time
}

func (row outcomeRow) outcome() (Outcome, error) {
	var evidence Evidence
	if err := json.Unmarshal([]byte(row.Evidence), &evidence); err != nil {
		return Outcome{}, fmt.Errorf("rsi: the evidence of %s: %w", row.TurnID, err)
	}
	return Outcome{
		Turn: row.TurnID, Thread: row.ThreadID, User: row.UserID, Label: Label(row.Label),
		Confidence: row.Confidence, Layer: row.Layer, Evidence: evidence, At: row.LabeledAt,
	}, nil
}

// Put keeps an outcome, replacing the earlier one for the same turn.
func (s *Store) Put(o Outcome) error {
	evidence, err := json.Marshal(o.Evidence)
	if err != nil {
		return err
	}
	if o.At.IsZero() {
		o.At = time.Now().UTC()
	}
	if o.Layer == "" {
		o.Layer = "unknown"
	}
	err = s.g.Exec(`INSERT INTO turn_outcomes(turn_id, thread_id, user_id, label, confidence, layer, evidence, labeled_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(turn_id) DO UPDATE SET thread_id = excluded.thread_id, user_id = excluded.user_id,
			label = excluded.label, confidence = excluded.confidence, layer = excluded.layer,
			evidence = excluded.evidence, labeled_at = excluded.labeled_at`,
		o.Turn, o.Thread, o.User, string(o.Label), o.Confidence, o.Layer, string(evidence), o.At).Error
	if err != nil {
		return fmt.Errorf("rsi: outcome %s: %w", o.Turn, err)
	}
	return nil
}

func (s *Store) Outcome(turn string) (Outcome, error) {
	var row outcomeRow
	err := s.g.Raw(`SELECT turn_id, thread_id, user_id, label, confidence, layer, evidence, labeled_at
		FROM turn_outcomes WHERE turn_id = ?`, turn).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Outcome{}, ErrNotFound
	}
	if err != nil {
		return Outcome{}, fmt.Errorf("rsi: outcome %s: %w", turn, err)
	}
	return row.outcome()
}

func (s *Store) Outcomes(limit int) ([]Outcome, error) {
	var rows []outcomeRow
	err := s.g.Raw(`SELECT turn_id, thread_id, user_id, label, confidence, layer, evidence, labeled_at
		FROM turn_outcomes ORDER BY labeled_at DESC LIMIT ?`, limit).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: outcomes: %w", err)
	}
	out := make([]Outcome, len(rows))
	for i, row := range rows {
		o, err := row.outcome()
		if err != nil {
			return nil, err
		}
		out[i] = o
	}
	return out, nil
}

func (s *Store) Counts() (map[Label]int, error) {
	var rows []struct {
		Label string
		N     int
	}
	err := s.g.Raw(`SELECT label, count(*) AS n FROM turn_outcomes GROUP BY label`).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("rsi: outcome counts: %w", err)
	}
	out := map[Label]int{}
	for _, row := range rows {
		out[Label(row.Label)] = row.N
	}
	return out, nil
}
