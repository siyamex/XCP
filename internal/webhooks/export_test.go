package webhooks

import (
	"context"
	"encoding/json"

	"github.com/siyamex/XCP/internal/jobs"
)

// DeliverForTest runs the delivery job as the worker would on a given attempt.
func (s *Service) DeliverForTest(ctx context.Context, deliveryID string, attempt, maxAttempts int) error {
	p, _ := json.Marshal(map[string]string{"delivery_id": deliveryID})
	_, err := s.deliverJob(ctx, &jobs.Job{Payload: p, Attempts: attempt, MaxAttempts: maxAttempts}, nopReporter{})
	return err
}

// QuotaForTest runs the hourly quota look.
func (s *Service) QuotaForTest(ctx context.Context) error {
	_, err := s.quotaJob(ctx, &jobs.Job{}, nopReporter{})
	return err
}

type nopReporter struct{}

func (nopReporter) Progress(int)        {}
func (nopReporter) Logf(string, ...any) {}
