package store

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/newsdiff/cheapshot/internal/provider"
)

const (
	StatusSubmitted  = "submitted"
	StatusCompleted  = "completed"
	StatusDownloaded = "downloaded"
	StatusCancelled  = "cancelled"
)

type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating db directory: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(wal)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("creating schema: %w", err)
	}

	return &Store{db: db}, nil
}

func (s *Store) Close() error {
	return s.db.Close()
}

func (s *Store) RecordSubmitted(providerName, inputFile, endpoint string, sub *provider.SubmitResult) (int64, error) {
	result, err := s.db.Exec(
		`INSERT INTO batches (provider, input_file, request_count, endpoint, status, remote_file_id, remote_batch_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		providerName, inputFile, sub.RequestCount, endpoint, StatusSubmitted, sub.RemoteFileID, sub.RemoteBatchID,
	)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}

// setCounts holds for a batch that has ended: a request without a success failed, whether or not the
// provider counts it as failed (it leaves out expired ones, and all of a batch refused as a whole).
const setCounts = `succeeded_count=?1, failed_count=MAX(?2, request_count-?1)`

// MarkCompleted leaves a downloaded or cancelled batch as it is: recover would take it up again, and
// the counts of a downloaded one come from the result lines.
func (s *Store) MarkCompleted(id int64, succeeded, failed int) error {
	_, err := s.db.Exec(
		`UPDATE batches SET `+setCounts+`, status=?3, completed_at=?4 WHERE id=?5 AND status NOT IN (?6, ?7)`,
		succeeded, failed, StatusCompleted, time.Now().UTC(), id, StatusDownloaded, StatusCancelled,
	)
	return err
}

func (s *Store) MarkDownloaded(id int64, outputFile string, succeeded, failed int) error {
	if succeeded+failed == 0 {
		batch, err := s.GetBatch(id)
		if err != nil {
			return err
		}
		succeeded, failed = batch.SucceededCount, batch.FailedCount
	}
	_, err := s.db.Exec(
		`UPDATE batches SET `+setCounts+`, status=?3, output_file=?4, downloaded_at=?5 WHERE id=?6`,
		succeeded, failed, StatusDownloaded, outputFile, time.Now().UTC(), id,
	)
	return err
}

func (s *Store) MarkCancelled(id int64) error {
	_, err := s.db.Exec(
		`UPDATE batches SET status=?, completed_at=? WHERE id=?`,
		StatusCancelled, time.Now().UTC(), id,
	)
	return err
}

func (s *Store) UpdatePollStatus(id int64, remoteStatus string) error {
	_, err := s.db.Exec(
		`UPDATE batches SET remote_status=?, last_polled_at=? WHERE id=?`,
		remoteStatus, time.Now().UTC(), id,
	)
	return err
}

const batchColumns = `id, provider, input_file, request_count, remote_file_id, remote_batch_id, endpoint, status, output_file, remote_status, succeeded_count, failed_count, created_at, completed_at, downloaded_at, last_polled_at`

func (s *Store) GetBatch(id int64) (*Batch, error) {
	return s.scanOne(`SELECT `+batchColumns+` FROM batches WHERE id=?`, id)
}

func (s *Store) GetBatchByRemoteID(remoteID string) (*Batch, error) {
	return s.scanOne(`SELECT `+batchColumns+` FROM batches WHERE remote_batch_id=?`, remoteID)
}

func (s *Store) ListBatches(providerFilter string) ([]*Batch, error) {
	query := `SELECT ` + batchColumns + ` FROM batches`
	var args []any
	if providerFilter != "" {
		query += ` WHERE provider=?`
		args = append(args, providerFilter)
	}
	query += ` ORDER BY created_at DESC`
	return s.scanMany(query, args...)
}

func (s *Store) ListNonTerminal(providerFilter string) ([]*Batch, error) {
	query := `SELECT ` + batchColumns + ` FROM batches WHERE status IN (?, ?) AND remote_batch_id<>''`
	args := []any{StatusSubmitted, StatusCompleted}
	if providerFilter != "" {
		query += ` AND provider=?`
		args = append(args, providerFilter)
	}
	query += ` ORDER BY created_at DESC`
	return s.scanMany(query, args...)
}

func (s *Store) scanOne(query string, args ...any) (*Batch, error) {
	row := s.db.QueryRow(query, args...)
	b := &Batch{}
	err := row.Scan(
		&b.ID, &b.Provider, &b.InputFile, &b.RequestCount,
		&b.RemoteFileID, &b.RemoteBatchID, &b.Endpoint,
		&b.Status, &b.OutputFile,
		&b.RemoteStatus,
		&b.SucceededCount, &b.FailedCount,
		&b.CreatedAt,
		&b.CompletedAt, &b.DownloadedAt, &b.LastPolledAt,
	)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return b, err
}

func (s *Store) scanMany(query string, args ...any) ([]*Batch, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var batches []*Batch
	for rows.Next() {
		b := &Batch{}
		if err := rows.Scan(
			&b.ID, &b.Provider, &b.InputFile, &b.RequestCount,
			&b.RemoteFileID, &b.RemoteBatchID, &b.Endpoint,
			&b.Status, &b.OutputFile,
			&b.RemoteStatus,
			&b.SucceededCount, &b.FailedCount,
			&b.CreatedAt,
			&b.CompletedAt, &b.DownloadedAt, &b.LastPolledAt,
		); err != nil {
			return nil, err
		}
		batches = append(batches, b)
	}
	return batches, rows.Err()
}
