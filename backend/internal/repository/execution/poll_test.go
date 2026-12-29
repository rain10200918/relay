package execution

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"relay/internal/provider"
)

type forecastTrace struct {
	*trace
	elapsed                int64
	activeKey, activeScope int
}

func (q *forecastTrace) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	q.calls = append(q.calls, statement{sql, args})
	return row(func(dest ...any) error {
		*dest[0].(*int64) = 100
		*dest[1].(*int64) = 180
		*dest[2].(*int64) = 200
		*dest[3].(*int) = 80
		*dest[4].(*int64) = q.elapsed
		*dest[5].(*int) = q.activeKey
		*dest[6].(*int) = q.activeScope
		return nil
	})
}

func TestAdaptiveAdvancePoll(t *testing.T) {
	for _, tc := range []struct {
		adaptive, first bool
		elapsed, want   int64
	}{
		{false, true, 0, 1}, {false, false, 0, 5},
		{true, true, 3, 12}, {true, true, 100, 1},
		{true, false, 100, 12}, {true, false, 400, 15},
	} {
		r := repository(t)
		r.SetAdaptive(tc.adaptive)
		q := &forecastTrace{trace: &trace{t: t}, elapsed: tc.elapsed}
		if err := r.advancePoll(t.Context(), q, "A", tc.first); err != nil {
			t.Fatal(err)
		}
		if tc.adaptive {
			q.checkOrder("poll_forecast(b.scope_id,a.model_id)", "update attempts")
		} else {
			q.checkOrder("update attempts")
		}
		last := q.calls[len(q.calls)-1]
		if !strings.Contains(last.sql, "update jobs") || last.args[0] != "A" || last.args[1] != tc.want {
			t.Fatalf("attempt and verify job must move together: %+v got %+v", tc, last)
		}
	}
}

func TestEmptyBoundPollFailsClosed(t *testing.T) {
	if _, err := repository(t).ClaimBoundPoll(t.Context(), "scope", ""); err == nil {
		t.Fatal("empty credential fell back to unbound claim")
	}
}

func TestSubmit429PersistsCooldownAndUnknownCase(t *testing.T) {
	q := &trace{t: t}
	res := provider.Result{Status: "unknown", Code: "RATE_LIMITED", RetryAfter: 7200}
	if err := repository(t).record(t.Context(), q, "A", "submit", res); err != nil {
		t.Fatal(err)
	}
	q.checkOrder("app_channel_events", "poll_cooldowns", "exception_cases")
	if q.calls[1].args[1] != int64(7200) || !strings.Contains(q.calls[1].sql, "greatest(") {
		t.Fatal("shortened cooldown")
	}
}

func TestActiveLoadBoundsAdaptiveChecks(t *testing.T) {
	for _, pair := range [][2]int{{12, 12}, {4, 25}} {
		r := repository(t)
		r.SetAdaptive(true)
		q := &forecastTrace{trace: &trace{t: t}, elapsed: 100, activeKey: pair[0], activeScope: pair[1]}
		if err := r.advancePoll(t.Context(), q, "A", false); err != nil {
			t.Fatal(err)
		}
		if q.calls[len(q.calls)-1].args[1] != int64(15) {
			t.Fatalf("ignored pressure %+v", pair)
		}
	}
}
