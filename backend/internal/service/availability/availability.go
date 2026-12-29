// Package availability limits the admin public-feed API to known error messages.
// Customer catalog projection and operator reports share one cached feed client.
package availability

import (
	"context"

	"relay/internal/fault"
	"relay/internal/provider/publicstatus"
)

type Source interface {
	Read(context.Context, string) (publicstatus.Report, error)
}

func Read(ctx context.Context, source Source, provider string) (publicstatus.Report, error) {
	report, err := source.Read(ctx, provider)
	if err == nil {
		return report, nil
	}
	status := 502
	switch err {
	case publicstatus.ErrUnknown:
		status = 404
	case publicstatus.ErrLimited:
		status = 429
	case publicstatus.ErrFormat, publicstatus.ErrStale, publicstatus.ErrRead:
	default:
		err = publicstatus.ErrRead
	}
	return publicstatus.Report{}, fault.New(status, "public_status", err.Error())
}
