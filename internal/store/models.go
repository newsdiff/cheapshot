package store

import (
	"database/sql"
	"time"
)

type Batch struct {
	ID             int64
	Provider       string
	InputFile      string
	RequestCount   int
	RemoteFileID   sql.NullString
	RemoteBatchID  sql.NullString
	Endpoint       sql.NullString
	Status         string
	OutputFile     sql.NullString
	RemoteStatus   sql.NullString
	SucceededCount int
	FailedCount    int
	CreatedAt      time.Time
	CompletedAt    sql.NullTime
	DownloadedAt   sql.NullTime
	LastPolledAt   sql.NullTime
}
