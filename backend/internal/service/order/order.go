// Package order coordinates the tenant's model, quote and order use cases.
// It has no HTTP or database dependency. The repository owns the atomic
// admission boundary and the service never submits requests to providers.
package order

import (
	"context"
	"errors"
	"time"

	"relay/internal/domain/identity"
	"relay/internal/domain/pricing"
	"relay/internal/dto"
	"relay/internal/fault"
)

type Repository interface {
	Models(context.Context) ([]map[string]any, error)
	Product(ctx context.Context, code, resolution, ratio string) (pricing.Product, error)
	Replay(ctx context.Context, idem, modelID, operation string, in dto.Input, cap *int64) (string, error)
	HasOffer(context.Context, string, dto.Input, int64, []int64) (bool, error)
	Durations(context.Context, []dto.Reference) ([]int64, error)
	Accept(ctx context.Context, idem, modelID, operation string, in dto.Input, cap *int64) (string, error)
	Tasks(ctx context.Context, id string) ([]map[string]any, error)
	Cancel(ctx context.Context, id string) (string, error)
	Balance(context.Context) (available, held int64, err error)
	Usage(ctx context.Context, after int64) ([]map[string]any, error)
}

type Service struct {
	repo Repository
	link func(string, string, time.Time) string
}

func New(repo Repository, link func(string, string, time.Time) string) *Service {
	return &Service{repo: repo, link: link}
}

func (s *Service) Models(ctx context.Context) ([]map[string]any, error) {
	return s.repo.Models(ctx)
}

func (s *Service) Quote(ctx context.Context, in dto.Input) (pricing.Quote, error) {
	p, normalized, err := s.product(ctx, in, "")
	if err != nil {
		return pricing.Quote{}, err
	}
	return s.calculate(ctx, p, normalized)
}

func (s *Service) Submit(ctx context.Context, idem, operation string, in dto.Input) (string, error) {
	if !identity.ValidIdem(idem) {
		return "", pricing.ErrInvalid
	}
	p, normalized, err := s.product(ctx, in, operation)
	if err != nil {
		return "", err
	}
	// A verified replay does not depend on current route availability or
	// input expiry. A new order still needs all checks before admission.
	existing, err := s.repo.Replay(ctx, idem, p.ID, operation, normalized, in.Max)
	if err != nil || existing != "" {
		return existing, err
	}
	if _, err := s.calculate(ctx, p, normalized); err != nil {
		return "", err
	}
	return s.repo.Accept(ctx, idem, p.ID, operation, normalized, in.Max)
}

func (s *Service) product(ctx context.Context, in dto.Input, op string) (pricing.Product, dto.Input, error) {
	if err := pricing.Validate(in); err != nil {
		return pricing.Product{}, dto.Input{}, err
	}
	p, err := s.repo.Product(ctx, in.Model, in.Resolution, in.Ratio)
	if err != nil {
		return p, dto.Input{}, err
	}
	normalized, err := p.Normalize(in, op)
	return p, normalized, err
}

func (s *Service) calculate(ctx context.Context, p pricing.Product, in dto.Input) (pricing.Quote, error) {
	if err := p.CheckReferences(in.Refs); err != nil {
		return pricing.Quote{}, err
	}
	var durations []int64
	if len(in.Refs) > 0 {
		var err error
		durations, err = s.repo.Durations(ctx, in.Refs)
		if err != nil {
			return pricing.Quote{}, err
		}
	}
	q, err := p.Quote(in, durations)
	if err != nil {
		return pricing.Quote{}, err
	}
	videoMS := make([]int64, 0, len(durations))
	for i, ref := range in.Refs {
		if ref.Type == "video" {
			videoMS = append(videoMS, durations[i])
		}
	}
	in.Ratio = q.Ratio
	available, err := s.repo.HasOffer(ctx, p.ID, in, q.Authorized, videoMS)
	if err != nil {
		return pricing.Quote{}, err
	}
	if !available {
		return pricing.Quote{}, pricing.ErrUnavailable
	}
	return q, nil
}

func (s *Service) Cancel(ctx context.Context, id string) error {
	status, err := s.repo.Cancel(ctx, id)
	if err != nil {
		return err
	}
	if status != "pending" && status != "canceled" {
		return fault.New(409, "cancel_closed", "任务已进入交付或已经结束，无法取消")
	}
	return nil
}

// Tasks signs fresh, short-lived links only for ready outputs on successful
// tasks. The public projection returned by the repository omits storage keys.
func (s *Service) Tasks(ctx context.Context, id string) ([]map[string]any, error) {
	rows, err := s.repo.Tasks(ctx, id)
	if err != nil {
		return nil, err
	}
	until := time.Now().Add(time.Hour)
	for _, row := range rows {
		items, ok := row["outputs"].([]any)
		if !ok {
			return nil, errors.New("invalid output list")
		}
		for _, item := range items {
			out, _ := item.(map[string]any)
			fileID, _ := out["file_id"].(string)
			if fileID == "" {
				return nil, errors.New("missing output file ID")
			}
			out["url"] = s.link("GET", fileID, until)
		}
	}
	return rows, nil
}

func (s *Service) Balance(ctx context.Context) (map[string]any, error) {
	available, held, err := s.repo.Balance(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{"available_mu": available, "held_mu": held, "currency": "CNY"}, nil
}

func (s *Service) Usage(ctx context.Context, after int64) ([]map[string]any, error) {
	return s.repo.Usage(ctx, after)
}
