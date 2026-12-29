// Package pricing validates the requested output and computes customer quotes.
// Procurement and customer sale prices use different contracts.
package pricing

import (
	"errors"
	"math"
	"math/big"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"relay/internal/dto"
)

const (
	Video = "video"
	Image = "image_generation"
)

var (
	ErrInvalid     = errors.New("invalid request")
	ErrSpec        = errors.New("unsupported spec")
	ErrReference   = errors.New("unsupported reference")
	ErrFile        = errors.New("file unavailable")
	ErrUnavailable = errors.New("route unavailable")
	ErrPrice       = errors.New("invalid price or amount overflow")
)

// Product holds the capabilities and the selected customer's sale terms.
type Product struct {
	ID, Media, Ratio                               string
	Supported, Available                           bool
	Durations                                      []int
	MinSeconds, MaxSeconds                         int
	MaxImages, MaxVideos, MaxAudios, MaxReferences int
	Billing                                        string
	Unit, StepMS, MinMS                            int64
	InputUnit, InputStepMS                         int64
}

type Quote struct {
	Authorized int64  `json:"authorized_mu"`
	Unit       int64  `json:"unit_mu"`
	Output     int64  `json:"output_mu"`
	InputMS    int64  `json:"input_ms"`
	Input      int64  `json:"input_mu"`
	Ratio      string `json:"aspect_ratio"`
}

func Validate(in dto.Input) error {
	if in.Max != nil && *in.Max < 0 ||
		strings.TrimSpace(in.Prompt) == "" || utf8.RuneCountInString(in.Prompt) > 4000 ||
		len(in.Refs) > 128 || in.Route != "" && in.Route != "standard" ||
		in.Mode != "" && in.Mode != "generate" {
		return ErrInvalid
	}
	return nil
}

// Normalize only removes transport defaults. Keep an omitted aspect ratio
// omitted so submit_order can recover the original value on a replay.
func (p Product) Normalize(in dto.Input, operation string) (dto.Input, error) {
	if !p.Supported || in.Duration < p.MinSeconds || in.Duration > p.MaxSeconds || len(p.Durations) > 0 && !slices.Contains(p.Durations, in.Duration) {
		return dto.Input{}, ErrSpec
	}
	switch p.Media {
	case "video":
		if (operation != "" && operation != Video) || in.Count != 0 {
			return dto.Input{}, ErrSpec
		}
	case "image":
		if (operation != "" && operation != Image) || (in.Count != 0 && in.Count != 1) {
			return dto.Input{}, ErrSpec
		}
		in.Count = 1
	default:
		return dto.Input{}, ErrSpec
	}
	in.Route, in.Mode, in.Max = "", "", nil
	return in, nil
}

func (p Product) CheckReferences(refs []dto.Reference) error {
	if !p.Available {
		return ErrUnavailable
	}
	if p.MaxReferences > 0 && len(refs) > p.MaxReferences {
		return ErrReference
	}
	left := map[string]int{"image": p.MaxImages, "video": p.MaxVideos, "audio": p.MaxAudios}
	for _, ref := range refs {
		if left[ref.Type] <= 0 || ref.Role != "reference_"+ref.Type || uuid.Validate(ref.ID) != nil {
			return ErrReference
		}
		left[ref.Type]--
	}
	return nil
}

// Quote uses verified durations in input order. The database rechecks all
// prices, file ownership and the spending cap atomically when accepting.
func (p Product) Quote(in dto.Input, durations []int64) (Quote, error) {
	q := Quote{Unit: p.Unit, Ratio: p.Ratio}
	if in.Ratio != "" {
		q.Ratio = in.Ratio
	}
	if len(durations) != len(in.Refs) {
		return Quote{}, ErrFile
	}
	if p.Unit < 0 || p.InputUnit < 0 {
		return Quote{}, ErrPrice
	}
	switch p.Billing {
	case "per_video", "per_image":
		q.Output = p.Unit
	case "per_second":
		if in.Duration <= 0 || int64(in.Duration) > math.MaxInt64/1000 {
			return Quote{}, ErrPrice
		}
		amount, err := seconds(int64(in.Duration)*1000, p.StepMS, p.MinMS, p.Unit)
		if err != nil {
			return Quote{}, err
		}
		q.Output = amount
	default:
		return Quote{}, ErrPrice
	}
	for i, r := range in.Refs {
		if r.Type != "video" {
			continue
		}
		ms := durations[i]
		if ms <= 0 || ms > 15000 {
			return Quote{}, ErrFile
		}
		amount, err := seconds(ms, p.InputStepMS, 0, p.InputUnit)
		if err != nil || amount > math.MaxInt64-q.Input {
			return Quote{}, ErrPrice
		}
		q.InputMS += ms
		q.Input += amount
	}
	if q.Input > math.MaxInt64-q.Output {
		return Quote{}, ErrPrice
	}
	q.Authorized = q.Output + q.Input
	return q, nil
}

// Match sale_line in 04_billing.sql. Round each segment up to its own
// billing step, then round half up to integer micro-yuan. Intermediate values
// may exceed int64 even when the final amount is representable.
func seconds(ms, step, minMS, unit int64) (int64, error) {
	if ms <= 0 || step <= 0 || minMS < 0 || unit < 0 {
		return 0, ErrPrice
	}
	n := big.NewInt(1 + (max(ms, minMS)-1)/step)
	n.Mul(n, big.NewInt(step))
	n.Mul(n, big.NewInt(unit))
	n.Add(n, big.NewInt(500))
	n.Quo(n, big.NewInt(1000))
	if !n.IsInt64() {
		return 0, ErrPrice
	}
	return n.Int64(), nil
}
