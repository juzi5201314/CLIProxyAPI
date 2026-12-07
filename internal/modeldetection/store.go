package modeldetection

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/MoeForge/moego/json"
	_ "modernc.org/sqlite"
)

type Store struct {
	db *sql.DB
}

const storedTimeFormat = "2006-01-02T15:04:05.000000000Z"

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("model detection: create data directory: %w", err)
	}
	dsn := (&url.URL{Scheme: "file", Path: path}).String() + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("model detection: open database: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("model detection: ping database: %w", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS model_detection_runs (
		id TEXT PRIMARY KEY,
		created_at TEXT NOT NULL,
		provider TEXT NOT NULL,
		name TEXT NOT NULL,
		model TEXT NOT NULL,
		protocol TEXT NOT NULL,
		decision TEXT NOT NULL,
		prediction TEXT NOT NULL,
		prediction_name TEXT NOT NULL,
		probability REAL,
		payload BLOB NOT NULL
	)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("model detection: initialize database: %w", err)
	}
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_model_detection_created_at ON model_detection_runs (created_at DESC)`); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("model detection: create index: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("model detection: restrict database permissions: %w", err)
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) Save(ctx context.Context, record Record) error {
	payload, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("model detection: encode result: %w", err)
	}
	decision := ""
	prediction := ""
	predictionName := ""
	var probability any
	if record.Analysis != nil {
		decision = record.Analysis.Decision
		prediction = record.Analysis.Prediction
		predictionName = record.Analysis.PredictionName
		if record.Analysis.Probability != nil {
			probability = *record.Analysis.Probability
		}
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO model_detection_runs
		(id, created_at, provider, name, model, protocol, decision, prediction, prediction_name, probability, payload)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, record.CreatedAt.UTC().Format(storedTimeFormat), record.Target.Provider,
		record.Target.Name, record.Target.Model, record.Options.Protocol, decision, prediction,
		predictionName, probability, payload)
	if err != nil {
		return fmt.Errorf("model detection: save result: %w", err)
	}
	return nil
}

func (s *Store) List(ctx context.Context, limit, offset int) ([]Summary, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, created_at, provider, name, model, protocol,
		decision, prediction, prediction_name, probability
		FROM model_detection_runs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("model detection: list results: %w", err)
	}
	defer func() { _ = rows.Close() }()

	items := make([]Summary, 0, limit)
	for rows.Next() {
		var item Summary
		var createdAt string
		var probability sql.NullFloat64
		if err := rows.Scan(&item.ID, &createdAt, &item.Provider, &item.Name, &item.Model, &item.Protocol,
			&item.Decision, &item.Prediction, &item.PredictionName, &probability); err != nil {
			return nil, fmt.Errorf("model detection: scan result: %w", err)
		}
		item.CreatedAt, err = time.Parse(time.RFC3339Nano, createdAt)
		if err != nil {
			return nil, fmt.Errorf("model detection: parse result time: %w", err)
		}
		if probability.Valid {
			item.Probability = &probability.Float64
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("model detection: read results: %w", err)
	}
	return items, nil
}

func (s *Store) Get(ctx context.Context, id string) (Record, error) {
	var payload []byte
	if err := s.db.QueryRowContext(ctx, `SELECT payload FROM model_detection_runs WHERE id = ?`, id).Scan(&payload); err != nil {
		if err == sql.ErrNoRows {
			return Record{}, ErrNotFound
		}
		return Record{}, fmt.Errorf("model detection: read result: %w", err)
	}
	var record Record
	if err := json.Unmarshal(payload, &record); err != nil {
		return Record{}, fmt.Errorf("model detection: decode result: %w", err)
	}
	return record, nil
}
