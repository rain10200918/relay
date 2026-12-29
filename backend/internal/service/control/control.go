// Package control composes operator use cases without HTTP, SQL or adapter dependencies.
package control

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"relay/internal/domain/billing"
	"relay/internal/fault"
)

type Repository interface {
	Overview(context.Context, int64) (map[string]any, error)
	Preview(context.Context, string, int, []int64) ([]map[string]any, error)
	SaveCatalog(context.Context, []json.RawMessage) error
	Reconcile(context.Context, billing.Statement) error
	SetEnabled(context.Context, bool) error
}
type Counter interface {
	Used(context.Context, string) (int64, error)
}
type Source interface {
	Catalog(context.Context) ([]json.RawMessage, error)
}
type Service struct {
	repo    Repository
	counter Counter
	catalog Source
	scope   string
}

func New(repo Repository, counter Counter, catalog Source, scope string) *Service {
	return &Service{repo, counter, catalog, scope}
}
func (s *Service) Overview(ctx context.Context) (map[string]any, error) {
	used, err := s.counter.Used(ctx, s.scope)
	if err != nil {
		return nil, err
	}
	return s.repo.Overview(ctx, used)
}
func (s *Service) Preview(ctx context.Context, platform string, duration int, video []int64) ([]map[string]any, error) {
	for _, ms := range video {
		if ms <= 0 || ms > 15000 {
			return nil, fault.New(422, "unsupported_duration", "参考视频时长应大于 0 且不超过 15 秒")
		}
	}
	if video == nil {
		video = []int64{}
	}
	rows, err := s.repo.Preview(ctx, platform, duration, video)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fault.New(422, "unsupported_spec", "该模型规格没有可试算的核准档位")
	}
	return rows, nil
}
func (s *Service) SetEnabled(ctx context.Context, enabled bool) error {
	return s.repo.SetEnabled(ctx, enabled)
}
func (s *Service) Reconcile(ctx context.Context, bill billing.Statement) error {
	bill.Source = strings.TrimSpace(bill.Source)
	if !bill.Valid() {
		return fault.New(422, "invalid_bill", "请核对派发编号、账单凭证和版本，原币扣款和退款需为非负数且最多六位小数")
	}
	return s.repo.Reconcile(ctx, bill)
}
func (s *Service) SyncCatalog(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := s.catalog.Catalog(ctx)
	if err != nil || len(rows) == 0 {
		return fault.New(502, "catalog", "目录同步失败，保留上一次快照")
	}
	return s.repo.SaveCatalog(ctx, rows)
}
