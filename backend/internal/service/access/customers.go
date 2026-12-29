package access

import (
	"context"
	"strings"

	"relay/internal/domain/identity"
)

func admin(p identity.Principal) bool {
	return p.Role == identity.Admin && p.KeyID == "" && p.UserID != ""
}
func (s *Service) Users(ctx context.Context, p identity.Principal, q string, page int) ([]identity.User, int, error) {
	if !admin(p) {
		return nil, 0, denied()
	}
	if page < 1 || page > 1000000 || len(q) > 512 {
		return nil, 0, invalid("请检查搜索和分页参数")
	}
	return s.store.Users(ctx, strings.TrimSpace(q), (page-1)*20)
}

type Detail struct {
	User  identity.User    `json:"user"`
	Keys  []identity.Key   `json:"keys"`
	Usage []identity.Entry `json:"usage"`
}

func (s *Service) Detail(ctx context.Context, p identity.Principal, id string) (d Detail, err error) {
	if !admin(p) {
		return d, denied()
	}
	if !validID(id) {
		return d, invalid("用户编号无效")
	}
	if d.User, err = s.store.User(ctx, identity.Customer, id); err != nil {
		return
	}
	if d.Keys, err = s.store.Keys(ctx, d.User.TenantID); err != nil {
		return
	}
	d.Usage, err = s.store.Entries(ctx, d.User.TenantID)
	return
}
func (s *Service) Update(ctx context.Context, p identity.Principal, id string, in identity.Policy) (identity.User, error) {
	if !admin(p) {
		return identity.User{}, denied()
	}
	if !validID(id) || in.Enabled == nil || in.MaxOutstanding < 1 || in.MaxOutstanding > 10000 {
		return identity.User{}, invalid("请检查用户、账号状态和在途上限")
	}
	if e := s.store.Update(ctx, p.UserID, id, in); e != nil {
		return identity.User{}, e
	}
	return s.store.User(ctx, identity.Customer, id)
}
func (s *Service) Adjust(ctx context.Context, p identity.Principal, id string, in identity.Adjustment) (identity.User, error) {
	if !admin(p) {
		return identity.User{}, denied()
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if !validID(id) || !validID(in.RequestID) || in.Delta == 0 || in.Delta < -1000000000000 || in.Delta > 1000000000000 || !validText(in.Reason, 200) {
		return identity.User{}, invalid("请检查用户、流水号、金额和调整原因")
	}
	in.RequestID = strings.ToLower(in.RequestID)
	if e := s.store.Adjust(ctx, p.UserID, id, in); e != nil {
		return identity.User{}, e
	}
	return s.store.User(ctx, identity.Customer, id)
}
