package recovery

import "context"

type Repository interface {
	RecoverDispatch(context.Context) error
	ExpireOrders(context.Context) error
	RequeueWaiting(context.Context) error
}

type Worker struct{ repo Repository }

func New(repo Repository) *Worker { return &Worker{repo: repo} }

// Recover abandoned sends before closing expired orders. Requeue only work
// still eligible for first dispatch; unknown submissions stay under review.
func (w *Worker) RunOnce(ctx context.Context) error {
	if err := w.repo.RecoverDispatch(ctx); err != nil {
		return err
	}
	if err := w.repo.ExpireOrders(ctx); err != nil {
		return err
	}
	return w.repo.RequeueWaiting(ctx)
}
