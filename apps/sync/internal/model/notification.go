package model

import "time"

type Notification struct {
	BatchID          int64
	State            string
	Source           NoticeRegistry
	Image            string
	Digest           string
	Targets          []NoticeTarget
	Duration         *time.Duration
	FinishedAt       *time.Time
	RecoveredBatches []int64
	RecoveredChanged bool
}

type NoticeRegistry struct {
	ID   string
	Host string
}

type NoticeTarget struct {
	Registry  NoticeRegistry
	Image     string
	State     string
	ErrorCode string
	Attempts  int
	Duration  *time.Duration
}
