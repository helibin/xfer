package model

import (
	"context"
	"errors"
	"time"
)

var ErrConflict = errors.New("event_conflict")
var ErrNotFound = errors.New("not_found")
var ErrBatchNotRetryable = errors.New("batch_not_retryable")
var ErrSourceChanged = errors.New("source_changed")
var ErrPolicyChanged = errors.New("policy_changed")
var ErrSourceUnavailable = errors.New("source_unavailable")
var ErrRetryTooSoon = errors.New("retry_too_soon")

const (
	HarborDefaultPush = "PUSH_ARTIFACT"
	HarborCloudPush   = "harbor.artifact.pushed"
)

type Event struct {
	ID         string `json:"id"`
	SourceID   string `json:"source_id"`
	Provider   string `json:"provider"`
	Source     string `json:"source"`
	Type       string `json:"type"`
	Repository string `json:"repository"`
	Reference  string `json:"reference"`
	Digest     string `json:"digest"`
	Hash       string `json:"-"`
}
type Task struct {
	ID         int64  `json:"id"`
	Target     string `json:"target"`
	Repository string `json:"repository"`
	State      string `json:"state"`
	Error      string `json:"error,omitempty"`
	Attempts   int    `json:"attempts"`
}
type Batch struct {
	ID           int64      `json:"id"`
	Source       string     `json:"source"`
	Repository   string     `json:"repository"`
	Tag          string     `json:"tag"`
	Digest       string     `json:"digest"`
	State        string     `json:"state"`
	Tasks        []Task     `json:"tasks"`
	CreatedAt    time.Time  `json:"created_at"`
	FinishedAt   *time.Time `json:"finished_at,omitempty"`
	RetryOf      *int64     `json:"retry_of,omitempty"`
	RetryBatchID *int64     `json:"retry_batch_id,omitempty"`
}
type BatchFilter struct {
	Limit                                  int
	BeforeID                               int64
	Source, Target, Repository, Tag, State string
}
type BatchPage struct {
	Items        []Batch `json:"items"`
	NextBeforeID int64   `json:"next_before_id,omitempty"`
}
type RetryResult struct {
	Batch   Batch `json:"batch"`
	Created bool  `json:"created"`
}
type Backend interface {
	Submit(context.Context, Event) (duplicate bool, err error)
	Batch(context.Context, int64) (Batch, error)
	Batches(context.Context, BatchFilter) (BatchPage, error)
	RetryBatch(context.Context, int64) (RetryResult, error)
	Ready(context.Context) error
}

// Sender receives only the destinations authorized for the selected channel.
type Sender func(context.Context, string, Notification) error
