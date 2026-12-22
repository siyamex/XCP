package billing

import "context"

// renewalDiscount is what a subscription's recurring coupon takes off a renewal (TODO A8).
func (s *Service) renewalDiscount(_ context.Context, _ subRow) (int64, error) { return 0, nil }
